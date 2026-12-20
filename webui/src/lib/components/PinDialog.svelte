<script lang="ts">
	import { api } from '#lib/api.js';
	import { t } from '#lib/i18n.svelte.js';
	import { actions } from '#lib/live.svelte.js';
	import { noFill } from '#lib/no-fill.js';
	import { GpioDirection } from '#lib/gen/steckwerk/v1/agent_pb.js';
	import type { Agent, Pin } from '#lib/gen/steckwerk/v1/control_pb.js';
	import Modal from './Modal.svelte';

	let { agents, pin, onclose }: { agents: Agent[]; pin: Pin | null; onclose: () => void } = $props();

	// The dialog is created anew for every pin, so the props only set the start.
	// svelte-ignore state_referenced_locally
	const start = { agentId: pin?.agentId ?? agents[0]?.id ?? '', config: pin?.config };
	let agentId = $state(start.agentId);
	// svelte-ignore state_referenced_locally
	let name = $state(pin?.name ?? '');
	let offset = $state<number | undefined>(start.config?.offset);
	let output = $state((start.config?.direction ?? GpioDirection.OUTPUT) === GpioDirection.OUTPUT);
	let activeLow = $state(start.config?.activeLow ?? false);
	let initialActive = $state(start.config?.initialActive ?? false);
	// svelte-ignore state_referenced_locally
	let lock = $state(pin?.lockWhilePrinting ?? true);

	const lines = $derived(agents.find((a) => a.id === agentId)?.lines ?? []);
	const usedBy = $derived(offset === undefined ? '' : (lines[offset]?.usedBy ?? ''));
	const taken = $derived(usedBy !== '' && usedBy !== 'steckwerk');

	async function save(e: SubmitEvent) {
		e.preventDefault();
		const done = await actions.run((force) =>
			api.setPin({
				force,
				pin: {
					id: pin?.id ?? '',
					agentId,
					name,
					lockWhilePrinting: lock,
					config: {
						offset,
						direction: output ? GpioDirection.OUTPUT : GpioDirection.INPUT,
						activeLow,
						initialActive: output && initialActive
					}
				}
			})
		);
		if (done || actions.question) onclose();
	}

	async function remove() {
		const done = await actions.run((force) => api.deletePin({ pinId: pin!.id, force }));
		if (done || actions.question) onclose();
	}
</script>

<Modal title={pin ? t(`Edit ${pin.name}`, `${pin.name} bearbeiten`) : t('New switch', 'Neuer Schalter')} {onclose}>
	<form onsubmit={save}>
		<label class="field">
			<span>Name</span>
			<input bind:value={name} required maxlength="80" placeholder={t('Printer power supply', 'Drucker-Netzteil')} {...noFill()} />
		</label>
		<div class="two">
			<label class="field">
				<span>Agent</span>
				<select bind:value={agentId} disabled={!!pin}>
					{#each agents as a (a.id)}<option value={a.id}>{a.name}</option>{/each}
				</select>
			</label>
			<label class="field">
				<span>GPIO</span>
				<input type="number" bind:value={offset} required min="0" max={Math.max(lines.length - 1, 0) || 63} {...noFill()} />
			</label>
		</div>
		{#if taken}
			<p class="note">
				{t(
					`GPIO ${offset} is in use by “${usedBy}”. The agent will take it as soon as it is free.`,
					`GPIO ${offset} benutzt gerade „${usedBy}“. Der Agent nimmt ihn, sobald er frei wird.`
				)}
			</p>
		{/if}
		<fieldset>
			<legend>{t('Direction', 'Richtung')}</legend>
			<label class="check"><input type="radio" bind:group={output} value={true} /> {t('Output, for switching', 'Ausgang, zum Schalten')}</label>
			<label class="check"><input type="radio" bind:group={output} value={false} /> {t('Input, for display', 'Eingang, zum Anzeigen')}</label>
		</fieldset>
		<fieldset>
			<legend>{t('On means', 'An bedeutet')}</legend>
			<label class="check"><input type="radio" bind:group={activeLow} value={false} /> {t('1 (3.3 V)', '1 (3,3 V)')}</label>
			<label class="check"><input type="radio" bind:group={activeLow} value={true} /> {t('0 (0 V), as with many relays', '0 (0 V), bei vielen Relais so')}</label>
		</fieldset>
		{#if output}
			<label class="check"><input type="checkbox" bind:checked={initialActive} /> {t('Switch on after the Pi restarts', 'Nach einem Neustart des Pi einschalten')}</label>
		{/if}
		<label class="check"><input type="checkbox" bind:checked={lock} /> {t('Lock while printing', 'Während eines Drucks sperren')}</label>
		{#if actions.error}<p class="problem">{actions.error}</p>{/if}
		<div class="buttons">
			{#if pin}<button type="button" class="plain danger" onclick={remove}>{t('Remove', 'Entfernen')}</button>{/if}
			<button type="button" class="push" onclick={onclose}>{t('Cancel', 'Abbrechen')}</button>
			<button class="primary" disabled={actions.busy}>{t('Save', 'Speichern')}</button>
		</div>
	</form>
</Modal>

<style>
	form {
		display: grid;
		gap: 14px;
	}
	.two {
		display: grid;
		grid-template-columns: 1fr 110px;
		gap: 12px;
	}
	input:not([type='checkbox'], [type='radio']),
	select {
		width: 100%;
	}
	fieldset {
		display: grid;
		gap: 4px;
		margin: 0;
		padding: 0;
		border: 0;
	}
	legend {
		padding: 0;
		margin-bottom: 2px;
		font-size: 13px;
		color: var(--muted);
	}
	.note {
		padding: 8px 10px;
		border-radius: 6px;
		background: var(--locked-bg);
		color: var(--locked);
	}
	.buttons {
		display: flex;
		gap: 8px;
	}
	.push {
		margin-left: auto;
	}
</style>
