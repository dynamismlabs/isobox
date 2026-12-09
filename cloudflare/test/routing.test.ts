import assert from 'node:assert/strict';
import fs from 'node:fs';
import { test } from 'node:test';
import {
  authorized,
  bindingFor,
  classFor,
  languageFromPath,
  languageList,
  LANGUAGES,
} from '../src/routing.ts';

test('has a container class for every language in languages.json', () => {
  const source = fs.readFileSync(new URL('../src/index.ts', import.meta.url), 'utf8');
  assert.ok(LANGUAGES.length >= 10);
  for (const language of LANGUAGES) {
    assert.match(source, new RegExp(`export class ${classFor(language)} extends LanguageContainer`));
  }
});

test('lists the languages without their images', () => {
  const { languages } = languageList();
  const python = languages.find((language) => language.id === 'python');
  assert.equal(languages.length, LANGUAGES.length);
  assert.equal(python?.run, 'python3 script.py');
  assert.equal('image' in (python || {}), false);
  assert.equal('compile' in (python || {}), false);
  assert.ok(languages.find((language) => language.id === 'java')?.compile);
});

test('reads the language from POST /run/{language}', () => {
  assert.equal(languageFromPath('/run/java'), 'java');
  assert.equal(languageFromPath('/run/cpp'), 'cpp');
  assert.equal(languageFromPath('/run/cobol'), null);
  assert.equal(languageFromPath('/run/java/extra'), null);
  assert.equal(languageFromPath('/run'), null);
});

test('names bindings and classes the way the wrangler config does', () => {
  assert.equal(bindingFor('csharp'), 'CSHARP');
  assert.equal(classFor('javascript'), 'JavascriptRunner');
  assert.equal(classFor('cpp'), 'CppRunner');
});

test('needs the exact bearer secret', () => {
  assert.equal(authorized('Bearer s3cret', 's3cret'), true);
  assert.equal(authorized('Bearer s3cre', 's3cret'), false);
  assert.equal(authorized('Bearer s3crett', 's3cret'), false);
  assert.equal(authorized('s3cret', 's3cret'), false);
  assert.equal(authorized(null, 's3cret'), false);
  // An unconfigured secret refuses everything
  assert.equal(authorized('Bearer ', ''), false);
  assert.equal(authorized('Bearer anything', undefined), false);
});
