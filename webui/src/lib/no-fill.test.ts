import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import { noFill } from './no-fill';

describe('noFill', () => {
	it('blocks password managers on ordinary fields', () => {
		expect(noFill()).toMatchObject({ autocomplete: 'off', 'data-1p-ignore': true, 'data-lpignore': 'true' });
		expect(noFill({ type: 'password' }).autocomplete).toBe('new-password');
	});

	it('leaves login fields fillable', () => {
		expect(noFill({ autocomplete: 'username' })).toEqual({ autocomplete: 'username' });
		expect(noFill({ type: 'password', autocomplete: 'current-password' })).toEqual({
			autocomplete: 'current-password'
		});
	});
});

function svelteFiles(dir: string): string[] {
	return readdirSync(dir).flatMap((name) => {
		const path = join(dir, name);
		if (statSync(path).isDirectory()) return svelteFiles(path);
		return name.endsWith('.svelte') ? [path] : [];
	});
}

describe('raw inputs', () => {
	it('every raw <input> and <textarea> spreads noFill()', () => {
		const offenders: string[] = [];
		for (const file of svelteFiles('src')) {
			const text = readFileSync(file, 'utf8');
			const tags = text.match(/<(input|textarea)\b[^>]*>/gs) ?? [];
			for (const tag of tags) {
				if (/type="(checkbox|radio|file|hidden)"/.test(tag)) continue;
				if (!tag.includes('noFill(') && !tag.includes('{...fill}')) offenders.push(file);
			}
		}
		expect(offenders).toEqual([]);
	});
});
