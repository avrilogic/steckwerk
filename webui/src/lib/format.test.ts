import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import { afterEach, describe, expect, it } from 'vitest';
import { clock, hexId, since } from './format';
import { setLang } from './i18n.svelte';

describe('format', () => {
	const now = new Date(2026, 11, 14, 20, 0);
	afterEach(() => setLang('en'));

	it('shows only the time for today, 24 h in both languages', () => {
		for (const lang of ['en', 'de']) {
			setLang(lang);
			expect(clock(timestampFromDate(new Date(2026, 11, 14, 9, 5)), now)).toBe('09:05');
			expect(clock(timestampFromDate(new Date(2026, 11, 14, 17, 30)), now)).toBe('17:30');
		}
	});
	it('adds the day for anything older', () => {
		const older = timestampFromDate(new Date(2026, 11, 12, 14, 2));
		expect(since(older, now)).toMatch(/^since 12\/12,? 14:02$/);
		setLang('de');
		expect(since(older, now)).toMatch(/^seit 12\.12\.,? 14:02$/);
	});
	it('shows nothing without a time', () => {
		expect(clock(undefined, now)).toBe('');
		expect(since(undefined, now)).toBe('');
	});
	it('pads VID:PID', () => {
		expect(hexId(0x424, 0xec00)).toBe('0424:ec00');
	});
});
