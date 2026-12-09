// Builds the language images (languages.json) and runs them on this machine.
//
//   node scripts/images.js build [--platform linux/amd64] [language...]
//       Builds each language's image with the agent added
//       (images/Dockerfile.agent), and writes .images/<arch>.json, the
//       dispatcher's list of them. A language with a `build` folder gets its
//       own image built from images/<folder> first; the others start from an
//       official image.
//   node scripts/images.js list [--platform linux/amd64]
//       Prints the image of each language.
//   node scripts/images.js smoke [language...]
//       Runs each language's hello program in its image (`once` mode).
//   node scripts/images.js smoke --url https://runner.example.com [language...]
//       The same through a running service (RUNNER_SERVICE_SECRET).
//   node scripts/images.js dispatch [--addr :8787] [--runtime runsc] [--platform linux/amd64]
//       Runs the dispatcher on this machine: POST /run/{language} runs each
//       program in a fresh container of the language's image. Needs
//       RUNNER_SERVICE_SECRET and the images from `build`.

const fs = require('fs');
const path = require('path');
const { spawnSync } = require('child_process');

const ROOT = path.join(__dirname, '..');
const IMAGES_DIR = path.join(ROOT, '.images');
const TABLE = JSON.parse(fs.readFileSync(path.join(ROOT, 'languages.json'), 'utf8'));
const LANGUAGES = TABLE.languages;

const nativePlatform = () => `linux/${process.arch === 'arm64' ? 'arm64' : 'amd64'}`;
const archOf = (platform) => platform.split('/')[1];
const tagOf = (image) => image.slice(image.lastIndexOf(':') + 1);

// The image a language's agent image builds on. Images built from images/ get
// a platform suffix when built for another platform, so they don't replace
// this machine's own.
const baseImage = (language, platform = nativePlatform()) => {
  const { image, build } = LANGUAGES[language];
  return build && platform !== nativePlatform() ? `${image}-${archOf(platform)}` : image;
};

// runner/python:3.14.8-slim-r1: the base image's tag and the release, which
// changes whenever the agent or the run script does. Another platform's image
// gets a suffix.
const agentImage = (language, platform = nativePlatform()) =>
  `runner/${language}:${tagOf(LANGUAGES[language].image)}-r${TABLE.release}${
    platform === nativePlatform() ? '' : `-${archOf(platform)}`
  }`;

const agentImages = (platform) =>
  Object.fromEntries(
    Object.keys(LANGUAGES).map((language) => [language, agentImage(language, platform)]),
  );

const docker = (args, options = {}) => {
  console.log(`\ndocker ${args.join(' ')}`);
  return spawnSync('docker', args, { stdio: 'inherit', ...options }).status === 0;
};

const option = (args, name, fallback) => {
  const index = args.indexOf(name);
  return index >= 0 ? args[index + 1] : fallback;
};

const positional = (args) =>
  args.filter((arg, i) => !arg.startsWith('--') && !(i > 0 && args[i - 1].startsWith('--')));

const chosen = (args) => {
  const requested = positional(args);
  const languages = requested.length ? requested : Object.keys(LANGUAGES);
  const unknown = languages.filter((language) => !LANGUAGES[language]);
  if (unknown.length) {
    throw new Error(
      `Unknown language: ${unknown.join(', ')}. Choose from: ${Object.keys(LANGUAGES).join(', ')}`,
    );
  }
  return languages;
};

// Builds a language's own image from images/<folder>, for a platform
const buildBase = (language, platform) => {
  const { build } = LANGUAGES[language];
  return docker([
    'buildx',
    'build',
    '--platform',
    platform,
    '--load',
    '--tag',
    baseImage(language, platform),
    path.join(ROOT, 'images', build),
  ]);
};

// The images built from images/ for a platform: what Cloudflare's builds of
// the agent images start from (cloudflare/deploy.js)
const buildBases = (platform, languages = Object.keys(LANGUAGES)) =>
  languages.filter((language) => LANGUAGES[language].build && !buildBase(language, platform));

const build = (args) => {
  const platform = option(args, '--platform', nativePlatform());
  const languages = chosen(args);

  const failed = languages.filter((language) => {
    if (LANGUAGES[language].build && !buildBase(language, platform)) {
      return true;
    }
    return !docker([
      'buildx',
      'build',
      '--platform',
      platform,
      '--load',
      '--build-arg',
      `BASE_IMAGE=${baseImage(language, platform)}`,
      '--build-arg',
      `LANGUAGE=${language}`,
      '--tag',
      agentImage(language, platform),
      '--file',
      path.join(ROOT, 'images/Dockerfile.agent'),
      ROOT,
    ]);
  });

  fs.mkdirSync(IMAGES_DIR, { recursive: true });
  const manifest = path.join(IMAGES_DIR, `${archOf(platform)}.json`);
  fs.writeFileSync(manifest, `${JSON.stringify(agentImages(platform), null, 2)}\n`);
  console.log(`\nWrote ${path.relative(ROOT, manifest)}`);

  if (failed.length) {
    console.error(`Failed: ${failed.join(', ')}`);
    return 1;
  }
  return 0;
};

// One hello program, in the image or through a service: its answer, or why not
const hello = (language, url) => {
  const request = JSON.stringify({ source: LANGUAGES[language].hello, stdin: 'world\n' });

  if (!url) {
    const result = spawnSync(
      'docker',
      [
        'run',
        '--rm',
        '-i',
        '--pull',
        'never',
        '--network',
        'none',
        '--memory',
        '1g',
        '--read-only',
        '--tmpfs',
        '/tmp:rw,exec,size=512m',
        '--user',
        '65534:65534',
        '--entrypoint',
        '/usr/local/bin/runner-agent',
        agentImage(language),
        'once',
      ],
      { input: request, encoding: 'utf8' },
    );
    return result.stdout || result.stderr;
  }

  const result = spawnSync(
    'curl',
    [
      '-sS',
      '-X',
      'POST',
      '-H',
      `authorization: Bearer ${process.env.RUNNER_SERVICE_SECRET || ''}`,
      '-H',
      'content-type: application/json',
      '--data-binary',
      '@-',
      `${url.replace(/\/+$/, '')}/run/${language}`,
    ],
    { input: request, encoding: 'utf8' },
  );
  return result.stdout || result.stderr;
};

const smoke = (args) => {
  const url = option(args, '--url', '');
  const failed = chosen(args).filter((language) => {
    const started = Date.now();
    const answer = hello(language, url);
    let response = {};
    try {
      response = JSON.parse(answer);
    } catch (error) {
      // reported below
    }
    const ok = response.run && response.run.stdout.trim() === 'hello, world';
    const seconds = ((Date.now() - started) / 1000).toFixed(1);
    console.log(`${ok ? 'ok  ' : 'FAIL'} ${language} (${seconds} s)${ok ? '' : `: ${answer.trim()}`}`);
    return !ok;
  });
  return failed.length ? 1 : 0;
};

// Builds the agent for this machine, in the Go image, so no Go install is needed
const agentBinary = () => {
  const goos = process.platform === 'darwin' ? 'darwin' : 'linux';
  const goarch = process.arch === 'arm64' ? 'arm64' : 'amd64';
  const output = path.join(ROOT, '.bin', `runner-agent-${goos}-${goarch}`);
  fs.mkdirSync(path.dirname(output), { recursive: true });

  const ok = docker([
    'run',
    '--rm',
    '-e',
    `GOOS=${goos}`,
    '-e',
    `GOARCH=${goarch}`,
    '-e',
    'CGO_ENABLED=0',
    '-v',
    `${ROOT}:/src`,
    '-w',
    '/src',
    'golang:1.27.2',
    'go',
    'build',
    '-trimpath',
    // The checkout belongs to another user than the container's root, so git
    // refuses to describe it; the binary doesn't need it
    '-buildvcs=false',
    '-o',
    `.bin/${path.basename(output)}`,
    './agent',
  ]);

  return ok ? output : null;
};

const dispatch = (args) => {
  if (!process.env.RUNNER_SERVICE_SECRET) {
    console.error('Set RUNNER_SERVICE_SECRET (callers send it as a bearer token).');
    return 1;
  }

  // Another platform's images run under emulation, to check them before a deploy
  const manifest = path.join(
    IMAGES_DIR,
    `${archOf(option(args, '--platform', nativePlatform()))}.json`,
  );
  if (!fs.existsSync(manifest)) {
    console.error(
      `No ${path.relative(ROOT, manifest)}: run \`node scripts/images.js build\` first.`,
    );
    return 1;
  }

  const binary = agentBinary();
  if (!binary) {
    return 1;
  }

  const dispatchArgs = ['dispatch', '-images', manifest, '-addr', option(args, '--addr', ':8787')];
  const containerRuntime = option(args, '--runtime', '');
  if (containerRuntime) {
    dispatchArgs.push('-runtime', containerRuntime);
  }

  console.log(`\n${binary} ${dispatchArgs.join(' ')}`);
  return spawnSync(binary, dispatchArgs, { stdio: 'inherit' }).status || 0;
};

module.exports = {
  LANGUAGES,
  agentImage,
  agentImages,
  baseImage,
  buildBases,
  nativePlatform,
};

if (require.main === module) {
  const [command, ...args] = process.argv.slice(2);
  const commands = {
    build,
    smoke,
    dispatch,
    list: (rest) => {
      console.log(JSON.stringify(agentImages(option(rest, '--platform', nativePlatform())), null, 2));
      return 0;
    },
  };

  if (!commands[command]) {
    console.error('Usage: node scripts/images.js build|list|smoke|dispatch [options]');
    process.exit(2);
  }

  try {
    process.exitCode = commands[command](args);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
