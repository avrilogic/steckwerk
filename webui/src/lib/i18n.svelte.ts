/**
 * The language of the interface. It is a setting of the whole installation:
 * the server sends it with every WatchResponse, and before login it sets the
 * cookie steckwerk_lang. Texts stay inline at the call site: t('Connect', 'Verbinden').
 */
export type Lang = 'en' | 'de';

/** A language as the server names it. Anything else, '' from an older server too, is English. */
export function toLang(value: string | null | undefined): Lang {
	return value === 'de' ? 'de' : 'en';
}

/** The language in a cookie string like document.cookie; English without steckwerk_lang. */
export function cookieLang(cookie: string): Lang {
	for (const part of cookie.split(';')) {
		const [name, value] = part.trim().split('=');
		if (name === 'steckwerk_lang') return toLang(value);
	}
	return 'en';
}

const initial = typeof document === 'undefined' ? 'en' : cookieLang(document.cookie);
let current = $state<Lang>(initial);
mark(initial);

/** Keeps <html lang> in step, for screen readers and hyphenation. */
function mark(value: Lang) {
	if (typeof document !== 'undefined') document.documentElement.lang = value;
}

export function lang(): Lang {
	return current;
}

/** Switches the interface at once, for example to what the server sent. */
export function setLang(value: string) {
	current = toLang(value);
	mark(current);
}

/** The text for the current language. */
export function t(en: string, de: string): string {
	return current === 'de' ? de : en;
}
