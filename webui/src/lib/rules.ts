import { RuleAction, type Device, type Rule } from './gen/steckwerk/v1/control_pb.js';
import { t } from './i18n.svelte.js';

/** The choices of the rule menu. "here" ties the rule to the device's port. */
export type Choice = 'auto' | 'auto-here' | 'show' | 'never';

/** The menu entries, labelled in the current language. */
export function choices(): { value: Choice; label: string }[] {
	return [
		{ value: 'auto', label: t('Automatic', 'Automatisch') },
		{ value: 'auto-here', label: t('Automatic, here only', 'Automatisch, nur hier') },
		{ value: 'show', label: t('Show only', 'Nur anzeigen') },
		{ value: 'never', label: t('Never', 'Nie') }
	];
}

/** What the menu shows for a device. */
export function choiceOf(device: Device, rules: Rule[]): Choice {
	switch (device.action) {
		case RuleAction.AUTO:
			return rules.find((r) => r.id === device.ruleId)?.busId ? 'auto-here' : 'auto';
		case RuleAction.NEVER:
			return 'never';
		default:
			return 'show';
	}
}

const actions: Record<Choice, RuleAction> = {
	auto: RuleAction.AUTO,
	'auto-here': RuleAction.AUTO,
	show: RuleAction.SHOW,
	never: RuleAction.NEVER
};

export type Change = {
	/** Rules that would win over the new one or no longer apply. */
	remove: string[];
	set: { agentId: string; vendorId: number; productId: number; busId: string; action: RuleAction; name: string };
};

/**
 * The rule changes for a new choice. A rule for this port only beats a general
 * one, so it has to go when the choice is meant for every port.
 */
export function changeFor(agentId: string, device: Device, rules: Rule[], choice: Choice, name?: string): Change {
	const usb = device.usb!;
	const same = rules.filter((r) => r.agentId === agentId && r.vendorId === usb.vendorId && r.productId === usb.productId);
	const here = same.find((r) => r.busId === usb.busId);
	const current = rules.find((r) => r.id === device.ruleId);
	const onlyHere = choice === 'auto-here' || (choice !== 'auto' && !!here);
	return {
		remove: !onlyHere && here ? [here.id] : [],
		set: {
			agentId,
			vendorId: usb.vendorId,
			productId: usb.productId,
			busId: onlyHere ? usb.busId : '',
			action: actions[choice],
			name: name ?? current?.name ?? ''
		}
	};
}
