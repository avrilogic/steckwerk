import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt';

const time = new Intl.DateTimeFormat('de-DE', { hour: '2-digit', minute: '2-digit' });
const dayTime = new Intl.DateTimeFormat('de-DE', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' });

/** Time of day, with the date unless it was today. */
export function clock(t: Timestamp | undefined, now = new Date()): string {
	if (!t) return '';
	const d = timestampDate(t);
	return (d.toDateString() === now.toDateString() ? time : dayTime).format(d);
}

/** "seit 14:02" or "seit 12.12., 14:02". */
export function since(t: Timestamp | undefined, now = new Date()): string {
	return t ? `seit ${clock(t, now)}` : '';
}

export function hexId(vendor: number, product: number): string {
	const h = (n: number) => n.toString(16).padStart(4, '0');
	return `${h(vendor)}:${h(product)}`;
}
