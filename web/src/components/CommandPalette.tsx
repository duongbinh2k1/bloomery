import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { useNavigate } from "react-router-dom";
import { SearchIcon } from "./icons";

export interface Command {
  id: string;
  label: string;
  hint?: string;
  to: string;
}

/** matchCommands keeps commands whose label contains every word of q, in order given. */
export function matchCommands(commands: Command[], q: string): Command[] {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean);
  return commands.filter((c) => words.every((w) => c.label.toLowerCase().includes(w)));
}

/** CommandPalette opens on ⌘K / Ctrl+K and jumps to a page or action. */
export function CommandPalette({ commands }: { commands: Command[] }) {
  const ref = useRef<HTMLDialogElement>(null);
  const navigate = useNavigate();
  const [q, setQ] = useState("");
  const [active, setActive] = useState(0);
  const shown = useMemo(() => matchCommands(commands, q), [commands, q]);

  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key.toLowerCase() === "k" && (e.metaKey || e.ctrlKey)) {
        e.preventDefault();
        const d = ref.current;
        if (!d) return;
        if (d.open) d.close();
        else {
          setQ("");
          setActive(0);
          d.showModal();
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const run = (c: Command | undefined) => {
    if (!c) return;
    ref.current?.close();
    navigate(c.to);
  };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActive((a) => Math.min(a + 1, shown.length - 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActive((a) => Math.max(a - 1, 0));
    } else if (e.key === "Enter") {
      e.preventDefault();
      run(shown[active]);
    }
  };

  return (
    <dialog ref={ref} className="palette" aria-label="Command palette" onKeyDown={onKey}>
      <label className="palette-input">
        <SearchIcon size={16} />
        <input
          autoFocus
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setActive(0);
          }}
          placeholder="Type a command or page"
          aria-label="Command"
          role="combobox"
          aria-expanded="true"
          aria-controls="palette-list"
          aria-activedescendant={shown[active] ? `cmd-${shown[active].id}` : undefined}
        />
        <span className="kbd">esc</span>
      </label>
      <ul id="palette-list" role="listbox" className="palette-list">
        {shown.map((c, i) => (
          <li
            key={c.id}
            id={`cmd-${c.id}`}
            role="option"
            aria-selected={i === active}
            onMouseEnter={() => setActive(i)}
            onClick={() => run(c)}
          >
            {c.label}
            {c.hint && <span className="note">{c.hint}</span>}
          </li>
        ))}
        {shown.length === 0 && <li className="note">No command matches.</li>}
      </ul>
    </dialog>
  );
}
