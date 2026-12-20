import { create } from '@bufbuild/protobuf';
import { afterEach, describe, expect, it } from 'vitest';
import { DeviceSchema, RuleAction, RuleSchema } from './gen/steckwerk/v1/control_pb.js';
import { setLang } from './i18n.svelte';
import { changeFor, choiceOf, choices } from './rules';

const usb = { busId: '1-1.3', vendorId: 0x1a86, productId: 0x7523 };
const general = create(RuleSchema, { id: 'g', agentId: 'pi', ...usb, busId: '', action: RuleAction.AUTO, name: 'Drucker' });
const here = create(RuleSchema, { id: 'h', agentId: 'pi', ...usb, action: RuleAction.AUTO, name: 'Drucker' });

describe('rules', () => {
	afterEach(() => setLang('en'));

	it('labels the menu in the current language', () => {
		expect(choices().map((c) => c.value)).toEqual(['auto', 'auto-here', 'show', 'never']);
		expect(choices().map((c) => c.label)).toEqual(['Automatic', 'Automatic, here only', 'Show only', 'Never']);
		setLang('de');
		expect(choices().map((c) => c.label)).toEqual(['Automatisch', 'Automatisch, nur hier', 'Nur anzeigen', 'Nie']);
	});

	it('tells a rule for one port from a general one', () => {
		expect(choiceOf(create(DeviceSchema, { usb, action: RuleAction.AUTO, ruleId: 'g' }), [general])).toBe('auto');
		expect(choiceOf(create(DeviceSchema, { usb, action: RuleAction.AUTO, ruleId: 'h' }), [here])).toBe('auto-here');
		expect(choiceOf(create(DeviceSchema, { usb, action: RuleAction.SHOW }), [])).toBe('show');
	});

	it('removes the port rule that would beat a general one', () => {
		const device = create(DeviceSchema, { usb, action: RuleAction.AUTO, ruleId: 'h' });
		const change = changeFor('pi', device, [here], 'auto');
		expect(change.remove).toEqual(['h']);
		expect(change.set).toMatchObject({ busId: '', action: RuleAction.AUTO, name: 'Drucker' });
	});

	it('keeps a port rule for this port when only the action changes', () => {
		const device = create(DeviceSchema, { usb, action: RuleAction.AUTO, ruleId: 'h' });
		const change = changeFor('pi', device, [here, general], 'never');
		expect(change.remove).toEqual([]);
		expect(change.set).toMatchObject({ busId: '1-1.3', action: RuleAction.NEVER });
	});
});
