/** Fields of a flat JSON Schema object form, and coercion of inputs to values. */
export type FieldKind = "string" | "enum" | "number" | "integer" | "boolean" | "json";

export interface Field {
  name: string;
  kind: FieldKind;
  title: string;
  description?: string;
  required: boolean;
  options?: string[];
}

type Schema = { [key: string]: unknown };

export function fields(schema: Schema): Field[] {
  const props = (schema.properties ?? {}) as Record<string, Schema>;
  const required = new Set(Array.isArray(schema.required) ? (schema.required as string[]) : []);
  return Object.keys(props).map((name) => {
    const p = props[name] ?? {};
    let kind: FieldKind = "json";
    if (Array.isArray(p.enum) && p.enum.every((v) => typeof v === "string")) kind = "enum";
    else if (p.type === "string") kind = "string";
    else if (p.type === "number") kind = "number";
    else if (p.type === "integer") kind = "integer";
    else if (p.type === "boolean") kind = "boolean";
    return {
      name,
      kind,
      title: typeof p.title === "string" ? p.title : name,
      description: typeof p.description === "string" ? p.description : undefined,
      required: required.has(name),
      options: kind === "enum" ? (p.enum as string[]) : undefined,
    };
  });
}

/**
 * values turns raw inputs into form values. Empty optional inputs are left
 * out; the server validates against the schema and has the final word.
 */
export function values(fs: Field[], raw: Record<string, string | boolean>): { values: Record<string, unknown>; errors: Record<string, string> } {
  const out: Record<string, unknown> = {};
  const errors: Record<string, string> = {};
  for (const f of fs) {
    const v = raw[f.name];
    if (f.kind === "boolean") {
      out[f.name] = v === true;
      continue;
    }
    const s = typeof v === "string" ? v.trim() : "";
    if (s === "") {
      if (f.required) errors[f.name] = "required";
      continue;
    }
    switch (f.kind) {
      case "number":
      case "integer": {
        const n = Number(s);
        if (!Number.isFinite(n) || (f.kind === "integer" && !Number.isInteger(n))) errors[f.name] = `must be ${f.kind === "integer" ? "an integer" : "a number"}`;
        else out[f.name] = n;
        break;
      }
      case "json":
        try {
          out[f.name] = JSON.parse(s);
        } catch {
          errors[f.name] = "must be JSON";
        }
        break;
      default:
        out[f.name] = s;
    }
  }
  return { values: out, errors };
}
