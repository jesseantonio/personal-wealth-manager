package svc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"
)

// maxBody é o tamanho máximo do corpo de uma requisição JSON.
const maxBody = 1 << 20

// WriteJSON responde com status e o corpo em JSON.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// WriteError responde com status e {"error": message}.
func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, map[string]string{"error": message})
}

// ReadJSON lê o corpo da requisição em out. Recusa campos desconhecidos,
// conteúdo depois do objeto e texto que não está em UTF-8.
func ReadJSON(w http.ResponseWriter, r *http.Request, out any) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		return err
	}
	// O decodificador troca bytes que não são UTF-8 por U+FFFD, em silêncio:
	// um nome enviado na codificação errada seria guardado estragado.
	if !utf8.Valid(body) {
		return errors.New("o corpo não está em UTF-8")
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("conteúdo inesperado depois do objeto JSON")
	}
	return nil
}

// Decode lê o corpo JSON em out, como ReadJSON. Se não der, responde 400 e
// devolve false.
func Decode(w http.ResponseWriter, r *http.Request, out any) bool {
	if err := ReadJSON(w, r, out); err != nil {
		WriteError(w, http.StatusBadRequest, "JSON inválido: "+err.Error())
		return false
	}
	return true
}

// PathID lê o parâmetro {id} do caminho. Se não for um UUID, responde 400 e
// devolve false.
func PathID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		WriteError(w, http.StatusBadRequest, "o id no caminho deve ser um UUID")
		return uuid.Nil, false
	}
	return id, true
}
