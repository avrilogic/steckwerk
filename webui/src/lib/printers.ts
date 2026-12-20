import { PrinterState, type WatchResponse } from './gen/steckwerk/v1/control_pb.js';
import { t } from './i18n.svelte.js';

type Printers = Pick<WatchResponse, 'printer' | 'octoprint'>;

/** One entry of the top bar. */
export type Line = { text: string; look: 'locked' | 'muted' };

/** What the printers do, for the top bar. Moonraker is only named if there is an OctoPrint, too. */
export function printerLines(s: Printers): Line[] {
	const lines: Line[] = [];
	const both = s.octoprint !== PrinterState.UNSPECIFIED;
	switch (s.printer) {
		case PrinterState.BUSY:
			lines.push({
				look: 'locked',
				text: both
					? t('Moonraker is printing, switching locked', 'Moonraker druckt, Schalten gesperrt')
					: t('Printer is printing, switching locked', 'Drucker druckt, Schalten gesperrt')
			});
			break;
		case PrinterState.FREE:
			lines.push({
				look: 'muted',
				text: both
					? t('Moonraker is not printing', 'Moonraker druckt nicht')
					: t('Printer is not printing', 'Drucker druckt nicht')
			});
			break;
		case PrinterState.UNKNOWN:
			lines.push({ look: 'locked', text: t('Moonraker is not responding', 'Moonraker antwortet nicht') });
	}
	switch (s.octoprint) {
		case PrinterState.BUSY:
			lines.push({ look: 'locked', text: t('OctoPrint is printing, disconnecting locked', 'OctoPrint druckt, Lösen gesperrt') });
			break;
		case PrinterState.FREE:
			lines.push({ look: 'muted', text: t('OctoPrint is not printing', 'OctoPrint druckt nicht') });
			break;
		case PrinterState.UNKNOWN:
			lines.push({ look: 'locked', text: t('OctoPrint does not tell its state', 'OctoPrint sagt nicht, ob es druckt') });
	}
	return lines;
}

/** Why no device may be disconnected now, '' if it may. Switches follow Moonraker alone. */
export function deviceLock(s: Printers): string {
	const printing = [
		...(s.printer === PrinterState.BUSY ? ['Moonraker'] : []),
		...(s.octoprint === PrinterState.BUSY ? ['OctoPrint'] : [])
	].join(', ');
	return printing && t(`Locked while printing (${printing})`, `Gesperrt, solange gedruckt wird (${printing})`);
}
