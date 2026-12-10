import { Container } from '@cloudflare/containers';
import { handle } from './handler.ts';
import { runWithRetry } from './retry.ts';
import { bindingFor } from './routing.ts';

// The runner on Cloudflare Containers (docs/hosting.md). POST /v1/run runs one
// program in a fresh container of its language's image (images/Dockerfile.agent:
// the language's image plus the agent), then destroys the container. Each
// container is its own VM, with no internet, so programs can't see each other
// or reach out.
//
// This Worker only checks and routes: the agent inside the image does the
// work, and callers speak the same API to any other host (the agent's dispatch
// mode on a Docker host, say). Moving off Cloudflare doesn't touch it or the
// callers.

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
  fetch: (request, env, ctx): Promise<Response> =>
    handle(request, env.RUNNER_SERVICE_SECRET, (language, body) => {
      const namespace = env[bindingFor(language)] as DurableObjectNamespace<LanguageContainer>;

      // A fresh container for every run, and for a second try if one fails
      // (src/retry.ts)
      return runWithRetry(async () => {
        const container = namespace.get(namespace.newUniqueId());

        try {
          const response = await container.fetch(
            new Request('http://container/v1/run', {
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
    }),
} satisfies ExportedHandler<Env>;
