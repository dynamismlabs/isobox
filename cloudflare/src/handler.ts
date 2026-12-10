// The API (docs/api.md), apart from the containers, so it can be tested
// anywhere. `run` runs a checked request's program.

import { json, NOT_FOUND, refuse, UNAUTHORIZED } from './answers.ts';
import { readRequest } from './request.ts';
import { authorized, languageList } from './routing.ts';

export const handle = async (
  request: Request,
  secret: string | undefined,
  run: (language: string, body: ArrayBuffer) => Promise<Response>,
): Promise<Response> => {
  const route = `${request.method} ${new URL(request.url).pathname}`;

  if (route === 'GET /health') {
    return new Response('ok');
  }

  if (route === 'GET /v1/languages') {
    return json(200, languageList());
  }

  if (route !== 'POST /v1/run') {
    return refuse(NOT_FOUND);
  }

  if (!authorized(request.headers.get('authorization'), secret)) {
    return refuse(UNAUTHORIZED);
  }

  const read = await readRequest(request);

  return 'problem' in read ? refuse(read.problem) : run(read.language, read.body);
};
