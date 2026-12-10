// Trying a run again when its container failed.
//
// The agent answers with what became of the program, even one that fails, or
// refuses a bad request; both are final. Anything else is the runner's own
// failure: the container didn't start, no instance was free, the connection
// dropped, or the agent couldn't do its work. The program then didn't run, or
// didn't finish, and running it again has no side effects, so the run gets one
// more fresh container.

import { refuse } from './answers.ts';

export const ATTEMPTS = 2;
export const RETRY_DELAY_MS = 1000;

export interface Failure {
  status: number;
  message: string;
}

const isJson = (response: Response) =>
  (response.headers.get('content-type') || '').startsWith('application/json');

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

// What the agent said went wrong, if this is from the agent
const agentsMessage = (text: string): string | null => {
  try {
    return JSON.parse(text).error.message || null;
  } catch (error) {
    return null;
  }
};

// One attempt: the agent's answer, or why there wasn't one
const attempt = async (send: () => Promise<Response>): Promise<Response | Failure> => {
  try {
    const response = await send();

    if (isJson(response) && response.status < 500) {
      return response;
    }

    const text = (await response.text().catch(() => '')).trim();
    return {
      status: response.status,
      message: agentsMessage(text) || text.slice(0, 300) || `HTTP ${response.status}`,
    };
  } catch (error) {
    return { status: 502, message: error instanceof Error ? error.message : String(error) };
  }
};

// `send` runs the program in a fresh container each time it's called
export const runWithRetry = async (
  send: () => Promise<Response>,
  {
    attempts = ATTEMPTS,
    wait = sleep,
  }: { attempts?: number; wait?: (ms: number) => Promise<void> } = {},
): Promise<Response> => {
  let failure: Failure = { status: 502, message: 'no attempt was made' };

  for (let i = 0; i < attempts; i += 1) {
    if (i > 0) {
      await wait(RETRY_DELAY_MS);
    }

    const result = await attempt(send);

    if (result instanceof Response) {
      return result;
    }

    failure = result;
  }

  // Out of capacity is worth trying again later; anything else is a failure
  return failure.status === 503 || failure.status === 429
    ? refuse(
        { status: 503, code: 'overloaded', message: 'Every container is busy. Try again soon' },
        { 'retry-after': '5' },
      )
    : refuse({
        status: 502,
        code: 'runner_error',
        message: `The run's container failed: ${failure.message}`,
      });
};
