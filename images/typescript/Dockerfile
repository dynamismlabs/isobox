# TypeScript: tsc 7 (the native compiler), then Node.js 24 LTS. Node's own
# types come with it, so programs can use console, require and process; a
# compile finds them with --typeRoots (languages.json).
FROM node:24.22.0-slim
RUN npm install --global typescript@7.0.2 @types/node@24.19.4 && npm cache clean --force
