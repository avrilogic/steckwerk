import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt';
import { lang, t, type Lang } from './i18n.svelte.js';

function formats(locale: string) {
	const clock = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' } as const;
	return {
		time: new Intl.DateTimeFormat(locale, clock),
		dayTime: new Intl.DateTimeFormat(locale, { day: '2-digit', month: '2-digit', ...clock })
	};
}

const byLang: Record<Lang, ReturnType<typeof formats>> = { en: formats('en-GB'), de: formats('de-DE') };

/** Time of day, with the date unless it was today. */
export function clock(t: Timestamp | undefined, now = new Date()): string {
	if (!t) return '';
	const d = timestampDate(t);
	const f = byLang[lang()];
	return (d.toDateString() === now.toDateString() ? f.time : f.dayTime).format(d);
}

/** "since 14:02" or "since 12/12, 14:02"; in German "seit 14:02" or "seit 12.12., 14:02". */
export function since(ts: Timestamp | undefined, now = new Date()): string {
	if (!ts) return '';
	const c = clock(ts, now);
	return t(`since ${c}`, `seit ${c}`);
}

export function hexId(vendor: number, product: number): string {
	const h = (n: number) => n.toString(16).padStart(4, '0');
	return `${h(vendor)}:${h(product)}`;
}
