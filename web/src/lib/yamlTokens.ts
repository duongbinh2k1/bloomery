/** A coarse tokenizer for showing YAML with colors; it never changes the text. */
export type TokenKind = "key" | "str" | "num" | "punct" | "comment" | "plain";
export interface Token {
  kind: TokenKind;
  text: string;
}

const LINE = /^(\s*(?:- )?)([^\s:#][^:#]*?)(:)(\s.*|)$/;

function value(v: string): Token[] {
  if (v === "") return [];
  const lead = v.match(/^\s*/)?.[0] ?? "";
  const rest = v.slice(lead.length);
  const out: Token[] = lead ? [{ kind: "plain", text: lead }] : [];
  if (/^-?\d+(\.\d+)?$/.test(rest) || /^(true|false|null)$/.test(rest)) out.push({ kind: "num", text: rest });
  else if (/^[|>[{]/.test(rest)) out.push({ kind: "punct", text: rest });
  else out.push({ kind: "str", text: rest });
  return out;
}

/** tokens splits one YAML line into colored parts whose texts join back to the line. */
export function tokens(line: string): Token[] {
  if (/^\s*#/.test(line)) return [{ kind: "comment", text: line }];
  const m = line.match(LINE);
  if (!m) {
    const dash = line.match(/^(\s*- )(.*)$/);
    return dash ? [{ kind: "punct", text: dash[1] }, ...value(dash[2])] : [{ kind: "plain", text: line }];
  }
  const out: Token[] = [{ kind: "plain", text: m[1] }, { kind: "key", text: m[2] }, { kind: "punct", text: m[3] }, ...value(m[4])];
  return out.filter((t) => t.text !== "");
}
