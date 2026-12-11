import { useState } from "react";
import { loadPref, savePref, type ThemePref } from "../lib/theme";
import { MonitorIcon, MoonIcon, SunIcon } from "./icons";

const OPTIONS: { pref: ThemePref; label: string; Icon: typeof SunIcon }[] = [
  { pref: "light", label: "Light theme", Icon: SunIcon },
  { pref: "dark", label: "Dark theme", Icon: MoonIcon },
  { pref: "system", label: "Match system theme", Icon: MonitorIcon },
];

/** ThemeSwitch picks light, dark or the OS setting; the choice is kept in this browser. */
export function ThemeSwitch() {
  const [pref, setPref] = useState<ThemePref>(loadPref);
  return (
    <div className="theme-switch" role="group" aria-label="Theme">
      {OPTIONS.map(({ pref: p, label, Icon }) => (
        <button
          key={p}
          type="button"
          aria-pressed={pref === p}
          aria-label={label}
          title={label}
          onClick={() => {
            savePref(p);
            setPref(p);
          }}
        >
          <Icon size={14} />
        </button>
      ))}
    </div>
  );
}
