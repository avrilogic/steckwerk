import { Code, ConnectError, createClient } from '@connectrpc/connect';
import { createConnectTransport } from '@connectrpc/connect-web';
import { ControlService } from './gen/steckwerk/v1/control_pb.js';
import { t } from './i18n.svelte.js';

export const api = createClient(
	ControlService,
	createConnectTransport({ baseUrl: typeof location === 'undefined' ? 'http://localhost' : location.origin })
);

export function codeOf(err: unknown): Code {
	return ConnectError.from(err).code;
}

/** The message of a failed call, ready to show. The server already writes it in the chosen language. */
export function errorText(err: unknown): string {
	const e = ConnectError.from(err);
	return e.rawMessage || t('The server is not responding.', 'Der Server antwortet nicht.');
}
