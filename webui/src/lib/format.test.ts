import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import { describe, expect, it } from 'vitest';
import { clock, hexId, since } from './format';

describe('format', () => {
	const now = new Date(2026, 11, 14, 20, 0);

	it('shows only the time for today', () => {
		expect(clock(timestampFromDate(new Date(2026, 11, 14, 9, 5)), now)).toBe('09:05');
	});
	it('adds the day for anything older', () => {
		expect(since(timestampFromDate(new Date(2026, 11, 12, 14, 2)), now)).toMatch(/^seit 12\.12\.,? 14:02$/);
	});
	it('pads VID:PID', () => {
		expect(hexId(0x424, 0xec00)).toBe('0424:ec00');
	});
});
