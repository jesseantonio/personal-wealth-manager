// Esconder os valores (o olho ao lado do patrimônio e na barra lateral).
//
// Não muda nenhum dado: marca a página, e o CSS borra todo número marcado como
// sensível. A escolha fica guardada neste navegador, e todos os botões de olho
// mostram o mesmo estado.
import { useSyncExternalStore } from "react";

const key = "carteira-privado";
const listeners = new Set<() => void>();

function read(): boolean {
  try {
    return localStorage.getItem(key) === "1";
  } catch {
    return false;
  }
}

let hidden = read();
document.documentElement.toggleAttribute("data-private", hidden);

function toggle() {
  hidden = !hidden;
  document.documentElement.toggleAttribute("data-private", hidden);
  try {
    localStorage.setItem(key, hidden ? "1" : "0");
  } catch {
    // Sem armazenamento (janela anônima): vale só para esta visita.
  }
  listeners.forEach((listener) => listener());
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** Os valores estão escondidos, e a função que mostra ou esconde. */
export function usePrivacy(): [boolean, () => void] {
  return [useSyncExternalStore(subscribe, () => hidden), toggle];
}
