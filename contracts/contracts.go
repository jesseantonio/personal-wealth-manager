// Package contracts embute os JSON Schemas das mensagens.
//
// Os schemas são a fonte da verdade dos contratos entre serviços:
//   - envelope.schema.json: o envelope comum a toda mensagem;
//   - messages/<type>.v<version>.schema.json: o payload de cada mensagem.
//
// Os tipos Go de messages/ são gerados por scripts/gen-contracts.sh.
package contracts

import "embed"

// Schemas contém envelope.schema.json e messages/*.schema.json.
//
//go:embed envelope.schema.json messages/*.schema.json
var Schemas embed.FS
