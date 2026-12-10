import assert from 'node:assert/strict';
import { test } from 'node:test';
import { json } from '../src/answers.ts';
import { handle } from '../src/handler.ts';

const PROGRAM = JSON.stringify({ language: 'python', source: "print('hi')" });

const send = async (
  method: string,
  path: string,
  { key, body, headers = {} }: { key?: string; body?: string; headers?: Record<string, string> } = {},
) => {
  const runs: Array<{ language: string; body: string }> = [];
  const response = await handle(
    new Request(`https://runner.example${path}`, {
      method,
      body,
      headers: { ...(key ? { authorization: `Bearer ${key}` } : {}), ...headers },
    }),
    's3cret',
    async (language, bytes) => {
      runs.push({ language, body: new TextDecoder().decode(bytes) });
      return json(200, { status: 'ok' });
    },
  );
  const text = await response.text();
  const code = text.startsWith('{') ? JSON.parse(text).error?.code : undefined;
  return { status: response.status, text, code, runs };
};

test('runs a program in its language, sending on the request as it came', async () => {
  const { status, runs } = await send('POST', '/v1/run', { key: 's3cret', body: PROGRAM });

  assert.equal(status, 200);
  assert.deepEqual(runs, [{ language: 'python', body: PROGRAM }]);
});

test('needs the key', async () => {
  for (const key of [undefined, 'wrong']) {
    const { status, code, runs } = await send('POST', '/v1/run', { key, body: PROGRAM });

    assert.equal(status, 401);
    assert.equal(code, 'unauthorized');
    assert.deepEqual(runs, []);
  }
});

test('starts no container for a bad request', async () => {
  const body = JSON.stringify({ language: 'python' });
  const { status, code, runs } = await send('POST', '/v1/run', { key: 's3cret', body });

  assert.equal(status, 400);
  assert.equal(code, 'invalid_request');
  assert.deepEqual(runs, []);
});

test('starts no container for a request that is too big', async () => {
  for (const { body, headers } of [
    { body: 'x'.repeat((8 << 20) + 1), headers: {} },
    { body: 'x', headers: { 'content-length': String((8 << 20) + 1) } },
  ]) {
    const { status, code, runs } = await send('POST', '/v1/run', { key: 's3cret', body, headers });

    assert.equal(status, 413);
    assert.equal(code, 'request_too_large');
    assert.deepEqual(runs, []);
  }
});

test('answers without a key to what needs none', async () => {
  assert.deepEqual((await send('GET', '/health')).text, 'ok');
  assert.ok(JSON.parse((await send('GET', '/v1/languages')).text).languages.length >= 10);
});

test('has nothing anywhere else', async () => {
  for (const [method, path] of [
    ['GET', '/'],
    ['GET', '/v1/run'],
    ['POST', '/run/python'],
    ['POST', '/v1/run/python'],
  ]) {
    const { status, code } = await send(method, path, {
      key: 's3cret',
      body: method === 'POST' ? PROGRAM : undefined,
    });

    assert.equal(status, 404);
    assert.equal(code, 'not_found');
  }
});
