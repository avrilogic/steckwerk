import { Code } from '@connectrpc/connect';
import { api, codeOf, errorText } from './api.js';
import type { WatchResponse } from './gen/steckwerk/v1/control_pb.js';
import { setLang } from './i18n.svelte.js';

/** The server's state, kept up to date over one open stream. */
class Live {
	state = $state.raw<WatchResponse | null>(null);
	/** Why there is no current state; '' while connected. */
	problem = $state('');

	/** Follows the server until signal aborts. signIn is called without a session. */
	async follow(signal: AbortSignal, signIn: () => void) {
		for (let wait = 500; !signal.aborted; wait = Math.min(wait * 2, 8000)) {
			try {
				for await (const s of api.watch({}, { signal })) {
					this.state = s;
					setLang(s.language);
					this.problem = '';
					wait = 500;
				}
			} catch (err) {
				if (signal.aborted) return;
				const code = codeOf(err);
				if (code === Code.Unauthenticated || code === Code.FailedPrecondition) return signIn();
				this.problem = errorText(err);
			}
			await new Promise((r) => setTimeout(r, wait));
		}
	}
}

export const live = new Live();

/** Runs calls the person started, and asks back where the server wants that. */
class Actions {
	error = $state('');
	/** A refused call that may be repeated with force. */
	question = $state<{ text: string; yes: () => void } | null>(null);
	busy = $state(false);

	/** Returns whether the call went through. */
	async run(call: (force: boolean) => Promise<unknown>, force = false): Promise<boolean> {
		this.error = '';
		this.busy = true;
		try {
			await call(force);
			return true;
		} catch (err) {
			if (codeOf(err) === Code.Aborted && !force) {
				this.question = { text: errorText(err), yes: () => void this.run(call, true) };
			} else {
				this.error = errorText(err);
			}
			return false;
		} finally {
			this.busy = false;
		}
	}
}

export const actions = new Actions();
