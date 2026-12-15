import { Code, ConnectError, createClient } from '@connectrpc/connect';
import { createConnectTransport } from '@connectrpc/connect-web';
import { ControlService } from './gen/steckwerk/v1/control_pb.js';

export const api = createClient(
	ControlService,
	createConnectTransport({ baseUrl: typeof location === 'undefined' ? 'http://localhost' : location.origin })
);

export function codeOf(err: unknown): Code {
	return ConnectError.from(err).code;
}

/** The message of a failed call, ready to show. */
export function errorText(err: unknown): string {
	const e = ConnectError.from(err);
	return e.rawMessage || 'Der Server antwortet nicht.';
}
