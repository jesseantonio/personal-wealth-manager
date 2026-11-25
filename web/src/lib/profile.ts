// O perfil (a pessoa) do painel (ADR-036).
//
// Cada perfil tem as próprias contas, salários, ordens e resumos. O perfil
// escolhido fica guardado neste navegador e vai em toda chamada da API, no
// cabeçalho X-Profile-Id. Sem escolha, vale o perfil Principal: o Core e o
// Analytics usam o Principal quando o cabeçalho não vem.

const key = "carteira-perfil";

/** O perfil escolhido, ou null para o Principal. */
export function currentProfile(): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

/**
 * Troca o perfil (null volta ao Principal) e recarrega o painel: tudo o que
 * estava na tela, em cache ou esperando um resumo era do perfil anterior.
 */
export function switchProfile(profileId: string | null) {
  try {
    if (profileId === null) localStorage.removeItem(key);
    else localStorage.setItem(key, profileId);
  } catch {
    // Sem armazenamento (janela anônima), não há como lembrar a escolha.
    return;
  }
  window.location.reload();
}

/** As iniciais de um nome, para o avatar: "Ana Paula Exemplo" vira "AP". */
export function initials(name: string): string {
  return (
    name
      .split(/\s+/)
      .filter((word) => /^\p{L}/u.test(word))
      .slice(0, 2)
      .map((word) => word[0]!.toUpperCase())
      .join("") || "?"
  );
}
