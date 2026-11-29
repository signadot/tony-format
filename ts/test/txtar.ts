// A txtar reader (golang.org/x/tools/txtar): commentary, then sections each
// opened by a line `-- <name> --` and holding every line up to the next such
// line, ending in a newline.

export interface Archive {
  comment: string;
  files: { name: string; data: string }[];
}

function marker(line: string): string | undefined {
  if (!line.startsWith("-- ") || !line.endsWith(" --") || line.length < 6) return undefined;
  return line.slice(3, line.length - 3).trim();
}

export function parseTxtar(text: string): Archive {
  const lines = text.split("\n");
  // A final newline leaves an empty last element, which is not a line.
  if (lines.length && lines[lines.length - 1] === "") lines.pop();
  const ar: Archive = { comment: "", files: [] };
  let cur: { name: string; data: string } | undefined;
  const body: string[] = [];
  const flush = () => {
    const data = body.length ? body.join("\n") + "\n" : "";
    if (cur) {
      cur.data = data;
      ar.files.push(cur);
    } else ar.comment = data;
    body.length = 0;
  };
  for (const line of lines) {
    const name = marker(line.replace(/\r$/, ""));
    if (name !== undefined) {
      flush();
      cur = { name, data: "" };
      continue;
    }
    body.push(line);
  }
  flush();
  return ar;
}

export interface Case {
  name: string;
  files: Map<string, string>;
}

// cases groups an archive's sections `<case>/<part>` by case, in case order.
export function cases(ar: Archive): Case[] {
  const byName = new Map<string, Case>();
  for (const f of ar.files) {
    const slash = f.name.indexOf("/");
    if (slash < 0) throw new Error(`section ${JSON.stringify(f.name)} is not <case>/<part>`);
    const name = f.name.slice(0, slash);
    let c = byName.get(name);
    if (!c) {
      c = { name, files: new Map() };
      byName.set(name, c);
    }
    c.files.set(f.name.slice(slash + 1), f.data);
  }
  return [...byName.values()].sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
}
