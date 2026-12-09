import { Container } from '@cloudflare/containers';
import { json, runWithRetry } from './retry';
import { authorized, bindingFor, languageFromPath, languageList } from './routing';

// The runner on Cloudflare Containers (docs/hosting.md). POST /run/{language}
// runs one program in a fresh container of the language's image
// (images/Dockerfile.agent: the language's image plus the agent), then
// destroys the container. Each container is its own VM, with no internet, so
// programs can't see each other or reach out.
//
// This Worker is only routing: the agent inside the image does the work, and
// callers speak the same API to any other host (the agent's dispatch mode on
// a Docker host, say). Moving off Cloudflare doesn't touch it or the callers.

class LanguageContainer extends Container {
  defaultPort = 8080;
  // Each run destroys its container when it's done; this only cleans up after
  // a run whose Worker died before it could
  sleepAfter = '2m';
  enableInternet = false;
}

// One class per language in languages.json: Cloudflare binds each class to one
// image (a test checks that every language has one)
export class JavascriptRunner extends LanguageContainer {}
export class TypescriptRunner extends LanguageContainer {}
export class PythonRunner extends LanguageContainer {}
export class JavaRunner extends LanguageContainer {}
export class CppRunner extends LanguageContainer {}
export class CsharpRunner extends LanguageContainer {}
export class GoRunner extends LanguageContainer {}
export class KotlinRunner extends LanguageContainer {}
export class SwiftRunner extends LanguageContainer {}
export class RustRunner extends LanguageContainer {}

type Env = {
  RUNNER_SERVICE_SECRET: string;
  [binding: string]: unknown;
};

export default {
  async fetch(request, env, ctx): Promise<Response> {
    const { pathname } = new URL(request.url);

    if (request.method === 'GET' && pathname === '/health') {
      return new Response('ok');
    }

    if (request.method === 'GET' && pathname === '/languages') {
      return json(200, languageList());
    }

    const language = languageFromPath(pathname);

    if (request.method !== 'POST' || !language) {
      return json(404, { error: 'Not found' });
    }

    if (!authorized(request.headers.get('authorization'), env.RUNNER_SERVICE_SECRET)) {
      return json(401, { error: 'Unauthorized' });
    }

    const namespace = env[bindingFor(language)] as DurableObjectNamespace<LanguageContainer>;
    const body = await request.arrayBuffer();

    // A fresh container for every run, and for a second try if one fails
    // (src/retry.ts)
    return runWithRetry(async () => {
      const container = namespace.get(namespace.newUniqueId());

      try {
        const response = await container.fetch(
          new Request('http://container/run', {
            method: 'POST',
            headers: { 'content-type': 'application/json' },
            body,
          }),
        );
        // Read all of it before the container goes
        return new Response(await response.arrayBuffer(), response);
      } finally {
        ctx.waitUntil(container.destroy().catch(() => undefined));
      }
    });
  },
} satisfies ExportedHandler<Env>;
