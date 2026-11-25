// O texto de um extrato OFX, como o banco o exportou.

/**
 * O texto do arquivo. Muitos bancos brasileiros exportam o OFX em
 * windows-1252 (CHARSET:1252 no cabeçalho); sem essa conversão, "SALÁRIO"
 * chegaria estragado.
 */
export async function readStatement(file: File): Promise<string> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  const head = new TextDecoder("ascii").decode(bytes.slice(0, 400)).toUpperCase();
  if (/CHARSET:\s*1252|ISO-8859-1|WINDOWS-1252/.test(head)) {
    return new TextDecoder("windows-1252").decode(bytes);
  }
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    return new TextDecoder("windows-1252").decode(bytes);
  }
}
