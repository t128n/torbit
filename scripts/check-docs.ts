import { existsSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";

const ROOT = resolve(import.meta.dir, "..");
const DOCS_DIR = join(ROOT, "docs");
const WRITE_URLS = process.argv.includes("--write-urls");

const errors: string[] = [];
function fail(msg: string): void {
  errors.push(msg);
}

/** GitHub-compatible heading slugifier. */
function slugify(heading: string): string {
  return heading
    .trim()
    .toLowerCase()
    .replace(/[`*~]/g, "")
    .replace(/[^\w\s-]/g, "")
    .replace(/\s+/g, "-");
}

function walkMarkdown(dir: string): string[] {
  if (!existsSync(dir)) return [];
  const out: string[] = [];
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    const st = statSync(full);
    if (st.isDirectory()) out.push(...walkMarkdown(full));
    else if (entry.endsWith(".md")) out.push(full);
  }
  return out.sort();
}

function extractAnchors(markdown: string): Set<string> {
  const anchors = new Set<string>();
  const counts = new Map<string, number>();
  let inFence = false;
  for (const line of markdown.split(/\r?\n/)) {
    if (/^```/.test(line.trim())) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;
    const m = /^#{1,6}\s+(.+)$/.exec(line);
    if (!m) continue;
    const base = slugify(m[1]);
    const n = counts.get(base) ?? 0;
    counts.set(base, n + 1);
    anchors.add(n === 0 ? base : `${base}-${n}`);
  }
  return anchors;
}

function stripFences(markdown: string): { lineNum: number; text: string }[] {
  const out: { lineNum: number; text: string }[] = [];
  let inFence = false;
  const lines = markdown.split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    if (/^```/.test(lines[i].trim())) {
      inFence = !inFence;
      continue;
    }
    if (!inFence) out.push({ lineNum: i + 1, text: lines[i] });
  }
  return out;
}

// 1. Collect all markdown files and their anchors
const topDocs = [
  join(ROOT, "README.md"),
  join(ROOT, "GLOSSARY.md"),
  join(ROOT, "AGENTS.md"),
  join(ROOT, "CHANGELOG.md"),
  join(ROOT, "patches", "README.md"),
  join(ROOT, "windows", "README.md"),
].filter((p) => existsSync(p));

const docFiles = walkMarkdown(DOCS_DIR);
const allMarkdown = [...topDocs, ...docFiles];
const anchorMap = new Map<string, Set<string>>();
const contentMap = new Map<string, string>();

for (const file of allMarkdown) {
  const text = readFileSync(file, "utf8");
  contentMap.set(file, text);
  anchorMap.set(file, extractAnchors(text));
}

// 2. Link & anchor check across all markdown files
const LINK_RE = /(?<!!)\[[^\]]*\]\(([^)]+)\)/g;
for (const file of allMarkdown) {
  const rel = relative(ROOT, file);
  for (const { lineNum, text } of stripFences(contentMap.get(file)!)) {
    for (const m of text.matchAll(LINK_RE)) {
      const raw = m[1].trim();
      if (!raw || /^(https?:|mailto:|#)/.test(raw)) {
        if (raw.startsWith("#")) {
          const anchor = raw.slice(1);
          if (!anchorMap.get(file)!.has(anchor)) {
            fail(`${rel}:${lineNum}: broken self-anchor #${anchor}`);
          }
        }
        continue;
      }
      const [pathPart, anchorPart] = raw.split("#");
      const target = resolve(dirname(file), pathPart);
      if (!existsSync(target)) {
        fail(`${rel}:${lineNum}: broken link target '${raw}'`);
        continue;
      }
      if (anchorPart && target.endsWith(".md")) {
        const targetAnchors = anchorMap.get(target);
        if (targetAnchors && !targetAnchors.has(anchorPart)) {
          fail(`${rel}:${lineNum}: broken anchor '#${anchorPart}' in '${pathPart}'`);
        }
      }
    }
  }
}

// 3. Coverage check (bridge CLI commands, PowerShell scripts, torbit config settings)
function extractH3Entries(file: string): { name: string; body: string; line: number }[] {
  if (!existsSync(file)) return [];
  const lines = readFileSync(file, "utf8").split(/\r?\n/);
  const entries: { name: string; bodyLines: string[]; line: number }[] = [];
  let current: { name: string; bodyLines: string[]; line: number } | null = null;
  let inFence = false;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (/^```/.test(line.trim())) inFence = !inFence;
    if (!inFence && /^###\s+/.test(line)) {
      if (current) entries.push(current);
      const rawName = line.replace(/^###\s+/, "").replace(/`/g, "").trim();
      current = { name: rawName, bodyLines: [], line: i + 1 };
    } else if (current) {
      current.bodyLines.push(line);
    }
  }
  if (current) entries.push(current);
  return entries.map((e) => ({ name: e.name, body: e.bodyLines.join("\n"), line: e.line }));
}

// 3a. Bridge CLI commands from packages/torbit-bridge/cli.go
const cliGo = readFileSync(join(ROOT, "packages", "torbit-bridge", "cli.go"), "utf8");
const cliBlock = cliGo.match(/func isCLICommand[\s\S]*?\n}/)?.[0] ?? "";
const bridgeCommands = new Set(
  [...cliBlock.matchAll(/"([a-z][a-z0-9-]*)"/g)]
    .map((m) => m[1])
    .filter((c) => c !== "help"),
);
const bridgeCliRef = join(DOCS_DIR, "reference", "bridge-cli.md");
if (!existsSync(bridgeCliRef)) {
  fail("docs/reference/bridge-cli.md is missing");
} else {
  const entries = extractH3Entries(bridgeCliRef);
  const documented = new Set(entries.map((e) => e.name));
  for (const cmd of bridgeCommands) {
    if (!documented.has(cmd)) fail(`docs/reference/bridge-cli.md: missing entry for command '${cmd}'`);
  }
  for (const docCmd of documented) {
    if (!bridgeCommands.has(docCmd)) {
      fail(`docs/reference/bridge-cli.md: stale entry '${docCmd}' not found in packages/torbit-bridge/cli.go`);
    }
  }
}

// 3b. PowerShell scripts
const psScripts = new Set<string>([
  ...readdirSync(join(ROOT, "windows")).filter((f) => f.endsWith(".ps1")),
  ...readdirSync(join(ROOT, "scripts")).filter((f) => f.endsWith(".ps1")),
]);
const scriptsRef = join(DOCS_DIR, "reference", "scripts.md");
if (!existsSync(scriptsRef)) {
  fail("docs/reference/scripts.md is missing");
} else {
  const entries = extractH3Entries(scriptsRef);
  const documented = new Set(entries.map((e) => e.name));
  for (const s of psScripts) {
    if (!documented.has(s)) fail(`docs/reference/scripts.md: missing entry for script '${s}'`);
  }
  for (const docS of documented) {
    if (!psScripts.has(docS)) fail(`docs/reference/scripts.md: stale entry '${docS}' not found in windows/ or scripts/`);
  }
}

// 3c. Torbit-specific config settings
const requiredConfig = [
  "ORBIT_GITHUB_URL",
  "ORBIT_MAIL_BRIDGE_REGISTRY_PATH",
  "ORBIT_ENV_FILE",
  "TORBIT_SESSION_TOKEN",
  "TORBIT_API_TOKEN",
  "upstream.lock",
];
const configRef = join(DOCS_DIR, "reference", "config.md");
if (!existsSync(configRef)) {
  fail("docs/reference/config.md is missing");
} else {
  const entries = extractH3Entries(configRef);
  const documented = new Set(entries.map((e) => e.name));
  for (const key of requiredConfig) {
    if (!documented.has(key)) fail(`docs/reference/config.md: missing entry for '${key}'`);
  }
}

// 4. Cross-links check
// 4a. Reference entries must link to ../learn/
const refFiles = walkMarkdown(join(DOCS_DIR, "reference"));
for (const refFile of refFiles) {
  const rel = relative(ROOT, refFile);
  for (const entry of extractH3Entries(refFile)) {
    if (!/\]\(\.\.\/learn\//.test(entry.body)) {
      fail(`${rel}:${entry.line}: entry '${entry.name}' must link to ../learn/`);
    }
  }
}

// 4b. Inline-code export mentions in quick-starts, learn, guides must link to reference
const nonRefFiles = [
  ...walkMarkdown(join(DOCS_DIR, "quick-starts")),
  ...walkMarkdown(join(DOCS_DIR, "learn")),
  ...walkMarkdown(join(DOCS_DIR, "guides")),
];
const exportTokens = [...psScripts, ...requiredConfig];
for (const file of nonRefFiles) {
  const rel = relative(ROOT, file);
  for (const { lineNum, text } of stripFences(contentMap.get(file)!)) {
    // Strip markdown links so linked mentions like [`bootstrap.ps1`](../reference/scripts.md#bootstrapps1) pass.
    const unlinked = text.replace(/\[[^\]]+\]\([^)]+\)/g, "");
    for (const token of exportTokens) {
      const escaped = token.replace(/\./g, "\\.");
      const re = new RegExp("`" + escaped + "`");
      if (re.test(unlinked)) {
        fail(`${rel}:${lineNum}: unlinked mention of \`${token}\` (must link to Reference)`);
      }
    }
  }
}

// 5. Examples check: every fenced block in structured docs must have a language tag; json blocks must parse
const structuredDocs = [...nonRefFiles, ...refFiles];
for (const file of structuredDocs) {
  const rel = relative(ROOT, file);
  const lines = contentMap.get(file)!.split(/\r?\n/);
  let inFence = false;
  let fenceLang = "";
  let fenceStart = 0;
  let buf: string[] = [];
  for (let i = 0; i < lines.length; i++) {
    const trimmed = lines[i].trim();
    if (!inFence && /^```/.test(trimmed)) {
      inFence = true;
      fenceLang = trimmed.slice(3).trim();
      fenceStart = i + 1;
      buf = [];
      if (!fenceLang) {
        fail(`${rel}:${fenceStart}: fenced code block must have an explicit language tag`);
      }
    } else if (inFence && /^```$/.test(trimmed)) {
      if (fenceLang === "json") {
        try {
          JSON.parse(buf.join("\n"));
        } catch (e) {
          fail(`${rel}:${fenceStart}: invalid JSON code block: ${(e as Error).message}`);
        }
      }
      inFence = false;
    } else if (inFence) {
      buf.push(lines[i]);
    }
  }
}

// 6. URL list & redirects check
const urlsPath = join(DOCS_DIR, "urls.json");
const redirectsPath = join(DOCS_DIR, "redirects.json");
const currentUrls: string[] = [];
for (const file of docFiles) {
  const rel = relative(ROOT, file).replace(/\\/g, "/");
  currentUrls.push(rel);
  for (const anchor of [...anchorMap.get(file)!].sort()) {
    currentUrls.push(`${rel}#${anchor}`);
  }
}
currentUrls.sort();
const currentSet = new Set(currentUrls);

const redirects = existsSync(redirectsPath)
  ? (JSON.parse(readFileSync(redirectsPath, "utf8")) as Record<string, string>)
  : {};
for (const [oldUrl, newUrl] of Object.entries(redirects)) {
  if (!currentSet.has(newUrl)) {
    fail(`docs/redirects.json: redirect target '${newUrl}' for '${oldUrl}' is not a current URL`);
  }
}

// Run the redirect-coverage check (URLs removed since the last commit of
// docs/urls.json must have a redirect) before --write-urls overwrites it,
// so a missing redirect is never silently erased.
let canWriteUrls = true;
if (existsSync(urlsPath)) {
  const committed = JSON.parse(readFileSync(urlsPath, "utf8")) as { urls: string[] };
  for (const oldUrl of committed.urls) {
    if (!currentSet.has(oldUrl) && !redirects[oldUrl]) {
      fail(`URL '${oldUrl}' left docs/urls.json without a redirect in docs/redirects.json`);
      canWriteUrls = false;
    }
  }
  if (!WRITE_URLS) {
    const committedSet = new Set(committed.urls);
    for (const newUrl of currentUrls) {
      if (!committedSet.has(newUrl)) {
        fail(`New URL '${newUrl}' is not in docs/urls.json (run: bun scripts/check-docs.ts --write-urls)`);
      }
    }
  }
} else if (!WRITE_URLS) {
  fail("docs/urls.json is missing (run: bun scripts/check-docs.ts --write-urls)");
}

if (WRITE_URLS) {
  if (canWriteUrls) {
    writeFileSync(urlsPath, JSON.stringify({ urls: currentUrls }, null, 2) + "\n", "utf8");
    console.log(`Wrote ${currentUrls.length} URLs to docs/urls.json`);
  } else {
    console.error("Not writing docs/urls.json: add the missing redirects above first.");
  }
}

if (errors.length > 0) {
  console.error(`Docs check failed with ${errors.length} error(s):`);
  for (const e of errors) console.error(`  - ${e}`);
  process.exit(1);
}
console.log(`Docs check passed (${allMarkdown.length} files, ${currentUrls.length} URLs).`);
