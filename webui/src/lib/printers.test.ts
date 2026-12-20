import { afterEach, expect, test } from 'vitest';
import { PrinterState } from './gen/steckwerk/v1/control_pb.js';
import { setLang } from './i18n.svelte.js';
import { deviceLock, printerLines } from './printers.js';

const { UNSPECIFIED: NONE, UNKNOWN, FREE, BUSY } = PrinterState;
const texts = (printer: PrinterState, octoprint: PrinterState) => printerLines({ printer, octoprint }).map((l) => l.text);

afterEach(() => setLang('en'));

test('with Moonraker alone nothing but the printer is named', () => {
	expect(texts(FREE, NONE)).toEqual(['Printer is not printing']);
	expect(texts(BUSY, NONE)).toEqual(['Printer is printing, switching locked']);
	expect(texts(NONE, NONE)).toEqual([]);
});

test('with OctoPrint both are named', () => {
	expect(texts(FREE, BUSY)).toEqual(['Moonraker is not printing', 'OctoPrint is printing, disconnecting locked']);
	expect(texts(NONE, UNKNOWN)).toEqual(['OctoPrint does not tell its state']);
});

test('either printer locks the devices', () => {
	expect(deviceLock({ printer: FREE, octoprint: UNKNOWN })).toBe('');
	expect(deviceLock({ printer: FREE, octoprint: BUSY })).toBe('Locked while printing (OctoPrint)');
	setLang('de');
	expect(deviceLock({ printer: BUSY, octoprint: BUSY })).toBe('Gesperrt, solange gedruckt wird (Moonraker, OctoPrint)');
});
