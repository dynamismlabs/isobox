// Checking a request before a container starts for it: a bad one shouldn't cost
// a container. The agent checks again, by the same rules (agent/request.go);
// testdata/requests.json holds both to them.

import table from '../../languages.json' with { type: 'json' };
import type { Problem } from './answers.ts';

const MAX_REQUEST_BYTES = 8 << 20;
const MAX_ENV_BYTES = 64 << 10;
const MAX_COMMAND_BYTES = 8 << 10;

const FIELDS = [
  'language',
  'source',
  'stdin',
  'limits',
  'env',
  'sourceFile',
  'compileCommand',
  'runCommand',
];

// No folders, and nothing hidden
const FILE_NAME = /^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$/;
const VARIABLE_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;

const invalid = (message: string): Problem => ({ status: 400, code: 'invalid_request', message });

const bytes = (text: string) => new TextEncoder().encode(text).length;

type Fields = Record<string, unknown>;

// The fields of a JSON object. A null is a field left out.
const fieldsOf = (value: unknown): Fields | null =>
  typeof value === 'object' && value !== null && !Array.isArray(value)
    ? Object.fromEntries(Object.entries(value).filter(([, field]) => field !== null))
    : null;

// The first field, alphabetically, that isn't one of the names
const unknownField = (fields: Fields, names: string[]) =>
  Object.keys(fields)
    .sort()
    .find((name) => !names.includes(name));

const checkLimits = (value: unknown): Problem | null => {
  const limits = fieldsOf(value);
  const names = Object.keys(table.maxLimits);

  if (!limits) {
    return invalid('limits must be an object');
  }

  const unknown = unknownField(limits, names);
  if (unknown !== undefined) {
    return invalid(`Unknown limit: ${unknown}. The limits are ${names.join(', ')}`);
  }

  for (const [name, max] of Object.entries(table.maxLimits)) {
    const limit = limits[name];
    const fits =
      limit === undefined || (Number.isInteger(limit) && Number(limit) >= 1 && Number(limit) <= max);
    if (!fits) {
      return invalid(`limits.${name} must be a whole number from 1 to ${max}`);
    }
  }

  return null;
};

const checkEnv = (value: unknown): Problem | null => {
  const env = fieldsOf(value);
  let size = 0;

  if (!env) {
    return invalid('env must be an object of strings');
  }

  for (const [name, text] of Object.entries(env)) {
    if (!VARIABLE_NAME.test(name)) {
      return invalid(
        `env has a bad name: ${name}. Names are letters, digits and underscores, and don't start with a digit`,
      );
    }
    if (typeof text !== 'string' || text.includes('\0')) {
      return invalid('env must be an object of strings');
    }
    size += bytes(name) + bytes(text);
  }

  return size > MAX_ENV_BYTES ? invalid('env can be at most 64 KB') : null;
};

// The language a request's body asks for, or what's wrong with it
export const checkRequest = (body: string): { language: string } | { problem: Problem } => {
  let request: Fields | null = null;

  try {
    request = fieldsOf(JSON.parse(body));
  } catch (error) {
    // reported below
  }

  if (!request) {
    return { problem: invalid('The body must be a JSON object') };
  }

  const unknown = unknownField(request, FIELDS);
  if (unknown !== undefined) {
    return {
      problem: invalid(`Unknown field: ${unknown}. The fields are ${FIELDS.join(', ')}`),
    };
  }

  for (const name of ['language', 'source', 'stdin', 'sourceFile', 'compileCommand', 'runCommand']) {
    if (name in request && typeof request[name] !== 'string') {
      return { problem: invalid(`${name} must be a string`) };
    }
  }

  const { language, source, sourceFile } = request as Record<string, string | undefined>;

  if (!language) {
    return { problem: invalid('language is required') };
  }
  if (!Object.hasOwn(table.languages, language)) {
    const languages = Object.keys(table.languages).sort().join(', ');
    return {
      problem: {
        status: 400,
        code: 'unknown_language',
        message: `language must be one of ${languages}`,
      },
    };
  }
  if (!source) {
    return { problem: invalid('source is required') };
  }
  if (sourceFile !== undefined && !FILE_NAME.test(sourceFile)) {
    return {
      problem: invalid(
        'sourceFile must be a plain file name of at most 64 letters, digits, dots, dashes and underscores',
      ),
    };
  }
  for (const name of ['compileCommand', 'runCommand']) {
    const command = request[name] as string | undefined;
    if (
      command !== undefined &&
      (!command || bytes(command) > MAX_COMMAND_BYTES || command.includes('\0'))
    ) {
      return { problem: invalid(`${name} must be a command of at most 8 KB`) };
    }
  }

  const problem =
    ('limits' in request && checkLimits(request.limits)) ||
    ('env' in request && checkEnv(request.env)) ||
    null;

  return problem ? { problem } : { language };
};

// A request's body and language, or what's wrong with it
export const readRequest = async (
  request: Request,
): Promise<{ body: ArrayBuffer; language: string } | { problem: Problem }> => {
  const tooLarge = {
    problem: {
      status: 413,
      code: 'request_too_large',
      message: 'The request can be at most 8 MB',
    },
  };

  // Refuse a big one by what it says of itself, before reading it
  if (Number(request.headers.get('content-length')) > MAX_REQUEST_BYTES) {
    return tooLarge;
  }

  const body = await request.arrayBuffer();
  if (body.byteLength > MAX_REQUEST_BYTES) {
    return tooLarge;
  }

  const checked = checkRequest(new TextDecoder().decode(body));
  return 'problem' in checked ? checked : { body, language: checked.language };
};
