export const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json', ...headers },
  });

// An answer to a request that got no result: what's wrong, for programs (the
// code, which never changes meaning) and for people (docs/api.md)
export interface Problem {
  status: number;
  code: string;
  message: string;
}

export const refuse = ({ status, code, message }: Problem, headers?: Record<string, string>) =>
  json(status, { error: { code, message } }, headers);

export const NOT_FOUND: Problem = {
  status: 404,
  code: 'not_found',
  message:
    'Nothing is here. POST /v1/run runs a program, and GET /v1/languages lists the languages',
};

export const UNAUTHORIZED: Problem = {
  status: 401,
  code: 'unauthorized',
  message: 'Send your key in the Authorization header: Bearer <key>',
};
