/**
 * Attributes that keep password managers out of a field (context playbook
 * "web-formulare"). Every field gets them unless it is a login field, which
 * says so with autocomplete="username" or "current-password".
 */
export type NoFillAttrs = Record<string, string | boolean | undefined>;

const LOGIN = new Set(['username', 'current-password']);

export function noFill(opts: { type?: string | null; autocomplete?: string | null } = {}): NoFillAttrs {
	if (opts.autocomplete && LOGIN.has(opts.autocomplete)) {
		return { autocomplete: opts.autocomplete };
	}
	return {
		autocomplete: opts.type === 'password' ? 'new-password' : 'off',
		'data-1p-ignore': true,
		'data-lpignore': 'true',
		'data-bwignore': true,
		'data-form-type': 'other'
	};
}
