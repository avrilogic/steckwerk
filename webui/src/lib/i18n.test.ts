import { afterEach, describe, expect, it, vi } from 'vitest';
import { cookieLang, lang, setLang, t } from './i18n.svelte';

describe('i18n', () => {
	afterEach(() => setLang('en'));

	it('picks the text of the current language', () => {
		expect(lang()).toBe('en');
		expect(t('Connect', 'Verbinden')).toBe('Connect');
		setLang('de');
		expect(t('Connect', 'Verbinden')).toBe('Verbinden');
	});

	it('treats an empty or unknown language as English', () => {
		setLang('de');
		setLang('');
		expect(lang()).toBe('en');
		setLang('fr');
		expect(lang()).toBe('en');
	});

	it('reads the cookie the server sets before login, else English', () => {
		expect(cookieLang('a=1; steckwerk_lang=de; b=2')).toBe('de');
		expect(cookieLang('steckwerk_lang=en')).toBe('en');
		expect(cookieLang('other_lang=de')).toBe('en');
		expect(cookieLang('')).toBe('en');
	});

	it('starts with the language of the cookie and marks <html lang>', async () => {
		vi.resetModules();
		vi.stubGlobal('document', { cookie: 'steckwerk_lang=de', documentElement: { lang: 'en' } });
		try {
			const fresh = await import('./i18n.svelte');
			expect(fresh.lang()).toBe('de');
			expect(fresh.t('Connect', 'Verbinden')).toBe('Verbinden');
			expect(document.documentElement.lang).toBe('de');
			fresh.setLang('en');
			expect(document.documentElement.lang).toBe('en');
		} finally {
			vi.unstubAllGlobals();
		}
	});
});
