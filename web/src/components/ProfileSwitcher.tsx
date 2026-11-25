// O seletor de perfil (ADR-036), no pé da barra lateral: um avatar com as
// iniciais da pessoa, que abre a lista dos perfis. Escolher um recarrega o
// painel nele. Um perfil novo é pedido ao Claude, como todo cadastro (ADR-033).
import { useEffect, useRef, useState } from "react";

import * as Icons from "@/components/icons";
import { cn } from "@/components/ui";
import type { Profile } from "@/lib/api";
import { useClaude } from "@/lib/claude";
import { currentProfile, initials, switchProfile } from "@/lib/profile";
import { useProfiles } from "@/lib/queries";

function Avatar({ name, active, size = "md" }: { name: string; active?: boolean; size?: "md" | "sm" }) {
  return (
    <span
      aria-hidden
      className={cn(
        "grid shrink-0 place-items-center rounded-full font-semibold",
        size === "md" ? "size-9 text-[12.5px]" : "size-7 text-[11px]",
        active ? "bg-accent text-bg" : "bg-surface-2 text-ink",
      )}
    >
      {initials(name)}
    </span>
  );
}

/** placement: "side" abre a lista à direita (barra lateral); "top", para baixo (celular). */
export function ProfileSwitcher({ placement }: { placement: "side" | "top" }) {
  const profiles = useProfiles();
  const { ask } = useClaude();
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const outside = (event: MouseEvent) => {
      if (!box.current?.contains(event.target as Node)) setOpen(false);
    };
    const escape = (event: KeyboardEvent) => event.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", outside);
    document.addEventListener("keydown", escape);
    return () => {
      document.removeEventListener("mousedown", outside);
      document.removeEventListener("keydown", escape);
    };
  }, [open]);

  const list = profiles.data?.profiles ?? [];
  const chosen = currentProfile() ?? profiles.data?.default;
  const current: Profile | undefined = list.find((p) => p.profileId === chosen);

  // O perfil guardado não existe mais (o banco foi recriado): volta ao Principal.
  useEffect(() => {
    if (profiles.data && currentProfile() && !current) switchProfile(null);
  }, [profiles.data, current]);

  if (!current) return null;

  function choose(profile: Profile) {
    setOpen(false);
    if (profile.profileId === current?.profileId) return;
    switchProfile(profile.profileId === profiles.data?.default ? null : profile.profileId);
  }

  return (
    <div ref={box} className="relative">
      <button
        type="button"
        onClick={() => setOpen((value) => !value)}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={`Perfil: ${current.name}. Trocar de perfil`}
        title={`Perfil: ${current.name}`}
        className="grid size-11 place-items-center rounded-xl transition-colors hover:bg-surface-2"
      >
        <Avatar name={current.name} active />
      </button>

      {open && (
        <div
          role="menu"
          aria-label="Perfis"
          className={cn(
            "absolute z-30 w-64 rounded-2xl bg-surface p-1.5 shadow-[0_8px_32px_rgba(0,0,0,0.16),0_0_0_1px_var(--line)]",
            placement === "side" ? "bottom-0 left-full ml-3" : "top-full right-0 mt-2",
          )}
        >
          <p className="px-3 pt-2 pb-1.5 text-[12px] text-muted">
            Cada perfil tem as próprias contas, salários e resumos.
          </p>
          {list.map((profile) => {
            const active = profile.profileId === current.profileId;
            return (
              <button
                key={profile.profileId}
                type="button"
                role="menuitemradio"
                aria-checked={active}
                aria-label={profile.name}
                onClick={() => choose(profile)}
                className={cn(
                  "flex w-full items-center gap-3 rounded-xl px-3 py-2 text-left text-[14px] transition-colors hover:bg-surface-2",
                  active && "bg-surface-2",
                )}
              >
                <Avatar name={profile.name} active={active} size="sm" />
                <span className="min-w-0 flex-1 truncate">{profile.name}</span>
                {active && (
                  <span className="text-accent">
                    <Icons.Check />
                  </span>
                )}
              </button>
            );
          })}
          <div className="my-1.5 border-t border-line" />
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              setOpen(false);
              ask("Crie um perfil novo chamado ");
            }}
            className="flex w-full items-center gap-3 rounded-xl px-3 py-2 text-left text-[14px] text-muted transition-colors hover:bg-surface-2 hover:text-ink"
          >
            <span className="grid size-7 place-items-center rounded-full border border-dashed border-line text-[15px]">
              +
            </span>
            Novo perfil, pelo Claude
          </button>
        </div>
      )}
    </div>
  );
}
