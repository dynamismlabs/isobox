import assert from 'node:assert/strict';
import fs from 'node:fs';
import { test } from 'node:test';
import { checkRequest } from '../src/request.ts';

// The agent passes the same cases (agent/request_test.go)
const cases: Array<{ name: string; body: unknown; error?: { code: string; message: string } }> =
  JSON.parse(fs.readFileSync(new URL('../../testdata/requests.json', import.meta.url), 'utf8'));

for (const { name, body, error } of cases) {
  test(`${error ? 'refuses' : 'accepts'} ${name}`, () => {
    // A string is the body as it is; anything else is its JSON
    const checked = checkRequest(typeof body === 'string' ? body : JSON.stringify(body));

    if (error) {
      assert.deepEqual(checked, { problem: { status: 400, ...error } });
    } else {
      assert.ok('language' in checked, JSON.stringify(checked));
    }
  });
}

test("refuses what's too big", () => {
  for (const field of [
    { env: { A: 'x'.repeat(64 << 10) } },
    { runCommand: 'x'.repeat((8 << 10) + 1) },
    { sourceFile: 'x'.repeat(65) },
  ]) {
    const checked = checkRequest(JSON.stringify({ language: 'python', source: 'x', ...field }));

    assert.equal('problem' in checked && checked.problem.code, 'invalid_request');
  }
});
