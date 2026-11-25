// Package envelope cria, serializa e valida as mensagens trocadas entre os
// serviços. Toda mensagem usa o mesmo envelope, e tanto o envelope quanto o
// payload são validados contra os JSON Schemas de contracts/.
package envelope

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/jesseantonio/personal-wealth-manager/contracts"
)

var (
	// ErrInvalid indica que o envelope ou o payload não valida contra o schema.
	ErrInvalid = errors.New("invalid message")
	// ErrUnknownType indica um par (type, version) sem schema em contracts/.
	ErrUnknownType = errors.New("unknown message type")
)

// Kind diz se a mensagem é um comando (um destinatário) ou um evento (vários).
type Kind string

const (
	KindCommand Kind = "command"
	KindEvent   Kind = "event"
)

// Envelope é o formato de toda mensagem.
type Envelope struct {
	MessageID     uuid.UUID       `json:"messageId"`
	CorrelationID string          `json:"correlationId"`
	Type          string          `json:"type"`
	Version       int             `json:"version"`
	OccurredAt    time.Time       `json:"occurredAt"`
	Payload       json.RawMessage `json:"payload"`

	// Subject é o assunto NATS do tipo ("cmd.<type>" ou "evt.<type>").
	// É preenchido pelo Registry e não faz parte do JSON.
	Subject string `json:"-"`
}

// Decode lê o payload do envelope no tipo T.
func Decode[T any](e Envelope) (T, error) {
	var out T
	if err := json.Unmarshal(e.Payload, &out); err != nil {
		return out, fmt.Errorf("%w: payload de %s v%d: %w", ErrInvalid, e.Type, e.Version, err)
	}
	return out, nil
}

// Registry conhece os schemas e valida as mensagens.
type Registry struct {
	envelope *jsonschema.Schema
	messages map[messageKey]message
	kinds    map[string]Kind
}

type messageKey struct {
	msgType string
	version int
}

type message struct {
	kind   Kind
	schema *jsonschema.Schema
}

// Default é o registro com os schemas de contracts/.
var Default = mustLoad(contracts.Schemas)

func mustLoad(fsys fs.FS) *Registry {
	r, err := LoadRegistry(fsys)
	if err != nil {
		panic(fmt.Sprintf("envelope: contratos inválidos: %v", err))
	}
	return r
}

var schemaFileRe = regexp.MustCompile(`^(.+)\.v([0-9]+)\.schema\.json$`)

// LoadRegistry lê envelope.schema.json e messages/<type>.v<version>.schema.json
// de fsys. Cada schema de mensagem declara "x-kind": "command" ou "event".
func LoadRegistry(fsys fs.FS) (*Registry, error) {
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()

	envelopeURL, _, err := addSchema(compiler, fsys, "envelope.schema.json")
	if err != nil {
		return nil, err
	}

	files, err := fs.Glob(fsys, "messages/*.schema.json")
	if err != nil {
		return nil, err
	}

	type pending struct {
		key  messageKey
		kind Kind
		url  string
	}
	var found []pending
	for _, file := range files {
		match := schemaFileRe.FindStringSubmatch(path.Base(file))
		if match == nil {
			return nil, fmt.Errorf("%s: nome fora do padrão <type>.v<version>.schema.json", file)
		}
		version, err := strconv.Atoi(match[2])
		if err != nil || version < 1 {
			return nil, fmt.Errorf("%s: versão inválida", file)
		}
		url, doc, err := addSchema(compiler, fsys, file)
		if err != nil {
			return nil, err
		}
		kind, _ := doc["x-kind"].(string)
		if Kind(kind) != KindCommand && Kind(kind) != KindEvent {
			return nil, fmt.Errorf(`%s: "x-kind" deve ser "command" ou "event"`, file)
		}
		found = append(found, pending{messageKey{match[1], version}, Kind(kind), url})
	}

	reg := &Registry{messages: map[messageKey]message{}, kinds: map[string]Kind{}}
	if reg.envelope, err = compiler.Compile(envelopeURL); err != nil {
		return nil, fmt.Errorf("envelope.schema.json: %w", err)
	}
	for _, p := range found {
		schema, err := compiler.Compile(p.url)
		if err != nil {
			return nil, fmt.Errorf("%s v%d: %w", p.key.msgType, p.key.version, err)
		}
		if prev, ok := reg.kinds[p.key.msgType]; ok && prev != p.kind {
			return nil, fmt.Errorf("%s: versões com x-kind diferentes", p.key.msgType)
		}
		reg.messages[p.key] = message{kind: p.kind, schema: schema}
		reg.kinds[p.key.msgType] = p.kind
	}
	return reg, nil
}

func addSchema(compiler *jsonschema.Compiler, fsys fs.FS, name string) (string, map[string]any, error) {
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		return "", nil, err
	}
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", name, err)
	}
	doc, ok := parsed.(map[string]any)
	if !ok {
		return "", nil, fmt.Errorf("%s: o schema deve ser um objeto", name)
	}
	url, _ := doc["$id"].(string)
	if url == "" {
		url = "mem:///" + name
	}
	if err := compiler.AddResource(url, doc); err != nil {
		return "", nil, fmt.Errorf("%s: %w", name, err)
	}
	return url, doc, nil
}

// Subject devolve o assunto NATS da versão 1 de um tipo: "cmd.<type>" para
// comandos e "evt.<type>" para eventos.
func (r *Registry) Subject(msgType string) (string, error) {
	return r.SubjectFor(msgType, 1)
}

// SubjectFor devolve o assunto NATS de uma versão de um tipo. A versão 1 fica
// no assunto do tipo; as outras, num assunto próprio, "<assunto>.v<versão>"
// (ADR-038). Assim versões incompatíveis convivem: quem consome a v1 nunca
// recebe a v2, e o efeito de uma mesma ocorrência nunca é aplicado duas vezes.
func (r *Registry) SubjectFor(msgType string, version int) (string, error) {
	kind, ok := r.kinds[msgType]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownType, msgType)
	}
	if _, ok := r.messages[messageKey{msgType, version}]; !ok {
		return "", fmt.Errorf("%w: %s v%d", ErrUnknownType, msgType, version)
	}
	subject := "evt." + msgType
	if kind == KindCommand {
		subject = "cmd." + msgType
	}
	if version > 1 {
		subject += ".v" + strconv.Itoa(version)
	}
	return subject, nil
}

// Stream devolve o stream do JetStream de um tipo: "CMD" para comandos e
// "EVT" para eventos.
func (r *Registry) Stream(msgType string) (string, error) {
	kind, ok := r.kinds[msgType]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownType, msgType)
	}
	if kind == KindCommand {
		return "CMD", nil
	}
	return "EVT", nil
}

// LogAttrs devolve os campos que toda linha de log sobre a mensagem leva. É
// por eles que se segue uma ordem pelos logs de todos os serviços.
//
//	log := s.log.With(env.LogAttrs()...)
func (e Envelope) LogAttrs() []any {
	return []any{"correlationId", e.CorrelationID, "messageId", e.MessageID}
}

// New cria um envelope com messageId (UUID v7) e occurredAt novos, e valida o
// payload contra o schema do tipo. Um payload inválido é erro de quem produz,
// e aparece aqui, antes de a mensagem ir para a outbox.
func (r *Registry) New(msgType string, version int, correlationID string, payload any) (Envelope, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, fmt.Errorf("%w: %s v%d: %w", ErrInvalid, msgType, version, err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Envelope{}, err
	}
	env := Envelope{
		MessageID:     id,
		CorrelationID: correlationID,
		Type:          msgType,
		Version:       version,
		OccurredAt:    time.Now().UTC().Truncate(time.Millisecond),
		Payload:       body,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return Envelope{}, err
	}
	return r.Parse(raw)
}

// Parse valida os bytes contra o schema do envelope e o payload contra o
// schema do (type, version).
func (r *Registry) Parse(data []byte) (Envelope, error) {
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return Envelope{}, fmt.Errorf("%w: JSON malformado: %w", ErrInvalid, err)
	}
	if err := r.envelope.Validate(instance); err != nil {
		return Envelope{}, fmt.Errorf("%w: envelope: %w", ErrInvalid, err)
	}

	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return Envelope{}, fmt.Errorf("%w: envelope: %w", ErrInvalid, err)
	}

	msg, ok := r.messages[messageKey{env.Type, env.Version}]
	if !ok {
		return Envelope{}, fmt.Errorf("%w: %s v%d", ErrUnknownType, env.Type, env.Version)
	}
	if err := msg.schema.Validate(instance.(map[string]any)["payload"]); err != nil {
		return Envelope{}, fmt.Errorf("%w: payload de %s v%d: %w", ErrInvalid, env.Type, env.Version, err)
	}

	env.Subject, _ = r.SubjectFor(env.Type, env.Version)
	return env, nil
}
