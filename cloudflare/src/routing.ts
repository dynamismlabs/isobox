// What the Worker needs to know about a request, kept free of Cloudflare's
// APIs so it can be tested anywhere (test/routing.test.ts).

import table from '../../languages.json' with { type: 'json' };

type Entry = (typeof table.languages)[keyof typeof table.languages];

// The languages the service runs: every one in languages.json. Each needs a
// container class in src/index.ts; a test checks.
export const LANGUAGES = Object.keys(table.languages);

// The Durable Object binding for a language's containers: JAVASCRIPT, CPP...
export const bindingFor = (language: string) => language.toUpperCase();

// The container class for a language: JavascriptRunner, CppRunner...
export const classFor = (language: string) =>
  `${language.charAt(0).toUpperCase()}${language.slice(1)}Runner`;

// GET /v1/languages: enough about each language to write a program for it,
// but not how its image is built
export const languageList = () => ({
  languages: Object.entries(table.languages)
    .sort(([a], [b]) => (a < b ? -1 : 1))
    .map(([id, entry]) => {
      const { name, version, sourceFile, run, limits, hello } = entry as Entry;
      const compile = (entry as { compile?: string }).compile;
      return {
        id,
        name,
        version,
        sourceFile,
        compileCommand: compile ?? null,
        runCommand: run,
        limits: { outputKb: table.defaultOutputKb, ...limits },
        hello,
      };
    }),
});

// "Bearer <secret>", compared in constant time. No secret configured refuses
// everything.
export const authorized = (header: string | null, secret: string | undefined) => {
  if (!secret || !header || !header.startsWith('Bearer ')) {
    return false;
  }

  const given = new TextEncoder().encode(header.slice('Bearer '.length));
  const expected = new TextEncoder().encode(secret);
  let difference = given.length ^ expected.length;
  for (let i = 0; i < expected.length; i++) {
    difference |= expected[i] ^ (given[i] ?? 0);
  }
  return difference === 0;
};
