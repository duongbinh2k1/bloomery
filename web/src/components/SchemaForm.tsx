import { useState } from "react";
import { fields, values, type Field } from "../lib/schemaForm";

/** SchemaForm renders a flat JSON Schema object as inputs. */
export function SchemaForm({ schema, onSubmit, busy, children, submitLabel = "Submit and approve", id }: {
  schema: Record<string, unknown>;
  onSubmit: (values: Record<string, unknown>) => void;
  busy: boolean;
  children?: React.ReactNode;
  submitLabel?: React.ReactNode;
  /** With an id the submit button is left out, for a button elsewhere (form={id}). */
  id?: string;
}) {
  const fs = fields(schema);
  const [raw, setRaw] = useState<Record<string, string | boolean>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const r = values(fs, raw);
    setErrors(r.errors);
    if (Object.keys(r.errors).length === 0) onSubmit(r.values);
  };
  const set = (f: Field, v: string | boolean) => setRaw((s) => ({ ...s, [f.name]: v }));
  return (
    <form className="stack" onSubmit={submit} noValidate id={id}>
      {fs.map((f) => (
        <label key={f.name} className="field">
          <span>
            {f.title}
            {f.required && <span aria-hidden="true"> *</span>}
          </span>
          {f.kind === "enum" ? (
            <select value={(raw[f.name] as string) ?? ""} onChange={(e) => set(f, e.target.value)} aria-invalid={!!errors[f.name]}>
              <option value="">—</option>
              {f.options!.map((o) => (
                <option key={o}>{o}</option>
              ))}
            </select>
          ) : f.kind === "boolean" ? (
            <input type="checkbox" checked={raw[f.name] === true} onChange={(e) => set(f, e.target.checked)} style={{ justifySelf: "start" }} />
          ) : f.kind === "json" ? (
            <textarea className="code" rows={3} value={(raw[f.name] as string) ?? ""} onChange={(e) => set(f, e.target.value)} aria-invalid={!!errors[f.name]} />
          ) : (
            <input
              type={f.kind === "string" ? "text" : "number"}
              step={f.kind === "integer" ? 1 : "any"}
              value={(raw[f.name] as string) ?? ""}
              onChange={(e) => set(f, e.target.value)}
              aria-invalid={!!errors[f.name]}
            />
          )}
          {f.description && <span className="note">{f.description}</span>}
          {errors[f.name] && <span className="error">{errors[f.name]}</span>}
        </label>
      ))}
      {children}
      {!id && (
        <div>
          <button className="btn primary" disabled={busy}>
            {submitLabel}
          </button>
        </div>
      )}
    </form>
  );
}
