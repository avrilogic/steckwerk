<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.js';
	import { actions, live } from '#lib/live.svelte.js';
	import { clock } from '#lib/format.js';
	import { noFill } from '#lib/no-fill.js';
	import { changeFor, choiceOf } from '#lib/rules.js';
	import { GpioDirection } from '#lib/gen/steckwerk/v1/agent_pb.js';
	import { PinState, PrinterState, type Agent, type Device, type Pin } from '#lib/gen/steckwerk/v1/control_pb.js';
	import AgentCard from '#lib/components/AgentCard.svelte';
	import Modal from '#lib/components/Modal.svelte';
	import PinDialog from '#lib/components/PinDialog.svelte';
	import Switch from '#lib/components/Switch.svelte';

	onMount(() => {
		const stop = new AbortController();
		void live.follow(stop.signal, () => goto('/login'));
		return () => stop.abort();
	});

	const s = $derived(live.state);
	const locked = $derived(s?.printer === PrinterState.BUSY);
	const online = $derived(s?.agents.filter((a) => a.online).length ?? 0);

	let joinCode = $state<{ code: string; until: string } | null>(null);
	let copied = $state(false);
	let pinDialog = $state<{ pin: Pin | null } | null>(null);
	let rename = $state<{ agent: Agent; device: Device; name: string } | null>(null);
	let removing = $state<Agent | null>(null);

	async function addAgent() {
		await actions.run(async () => {
			const r = await api.createJoinCode({});
			copied = false;
			joinCode = { code: r.code, until: clock(r.expires) };
		});
	}

	async function saveName(e: SubmitEvent) {
		e.preventDefault();
		if (!rename || !s) return;
		const { agent, device, name } = rename;
		const { set, remove } = changeFor(agent.id, device, s.rules, choiceOf(device, s.rules), name);
		const done = await actions.run(async () => {
			await api.setRule({ rule: set });
			for (const ruleId of remove) await api.deleteRule({ ruleId });
		});
		if (done) rename = null;
	}

	async function logout() {
		await actions.run(() => api.logout({}));
		live.state = null;
		await goto('/login');
	}

	function agentName(id: string) {
		return s?.agents.find((a) => a.id === id)?.name ?? id;
	}
</script>

<div class="top">
	<div class="bar">
		<h1>steckwerk</h1>
		{#if s}
			{#if live.problem}
				<span class="dot bad">Server nicht erreichbar, versuche es weiter</span>
			{:else}
				<span class="dot {online === s.agents.length ? 'good' : 'bad'}"
					>{online} von {s.agents.length} {s.agents.length === 1 ? 'Agent' : 'Agenten'} verbunden</span
				>
			{/if}
			{#if s.printer === PrinterState.BUSY}
				<span class="dot locked">Drucker druckt, Schalten gesperrt</span>
			{:else if s.printer === PrinterState.FREE}
				<span class="dot muted">Drucker druckt nicht</span>
			{:else if s.printer === PrinterState.UNKNOWN}
				<span class="dot locked">Moonraker antwortet nicht</span>
			{/if}
			<span class="right">
				<button onclick={addAgent}>Agent hinzufügen</button>
				<button class="plain" onclick={logout}>Abmelden</button>
			</span>
		{/if}
	</div>
</div>

<main>
	{#if actions.error && !pinDialog && !rename}
		<p class="alert" role="alert">
			{actions.error}
			<button class="plain" aria-label="Meldung schließen" onclick={() => (actions.error = '')}>✕</button>
		</p>
	{/if}

	{#if !s}
		<p class="muted">{live.problem || 'Lade …'}</p>
	{:else}
		{#each s.agents as agent (agent.id)}
			<AgentCard
				{agent}
				rules={s.rules}
				{locked}
				onrename={(device) => (rename = { agent, device, name: device.name })}
				onremove={() => (removing = agent)}
			/>
		{:else}
			<section class="panel empty">
				<h2>Noch kein Raspberry Pi verbunden</h2>
				<p class="muted">Erzeuge einen Beitrittscode und gib ihn auf dem Pi ein.</p>
				<button class="primary" onclick={addAgent}>Agent hinzufügen</button>
			</section>
		{/each}

		{#if s.agents.length}
			<section>
				<header>
					<h2>Schalter</h2>
					<button onclick={() => ((actions.error = ''), (pinDialog = { pin: null }))}>Neuer Schalter</button>
				</header>
				<div class="panel">
					{#each s.pins as pin (pin.id)}
						{@const output = pin.config?.direction === GpioDirection.OUTPUT}
						{@const known = pin.state !== PinState.UNSPECIFIED}
						{@const on = pin.state === PinState.ON}
						{@const pinLocked = locked && pin.lockWhilePrinting}
						<div class="pin">
							<div>
								<b>{pin.name}</b>
								<div class="mono muted">{agentName(pin.agentId)}, GPIO {pin.config?.offset}</div>
							</div>
							<div class="value">
								{#if output}
									<Switch
										{on}
										label={pin.name}
										disabled={!known || pinLocked || actions.busy}
										onchange={(active) => actions.run((force) => api.switchPin({ pinId: pin.id, active, force }))}
									/>
								{/if}
								<span class:muted={!known}>{known ? (on ? 'an' : 'aus') : 'unbekannt'}</span>
								{#if pinLocked}<span class="badge">gesperrt, druckt</span>{/if}
							</div>
							<span class="problem">{pin.problem}</span>
							<button onclick={() => ((actions.error = ''), (pinDialog = { pin }))}>Bearbeiten</button>
						</div>
					{:else}
						<p class="pin muted">Noch kein GPIO eingerichtet.</p>
					{/each}
				</div>
			</section>

			<section>
				<header><h2>Ereignisse</h2></header>
				<ol class="panel events">
					{#each s.events as e, i (i)}
						<li class:problem={e.problem}><time class="muted">{clock(e.time)}</time> {e.text}</li>
					{:else}
						<li class="muted">Seit dem Start des Servers ist nichts passiert.</li>
					{/each}
				</ol>
			</section>
		{/if}
		<p class="muted version">Version {s.version}</p>
	{/if}
</main>

{#if joinCode}
	{@const code = joinCode.code}
	<Modal title="Agent hinzufügen" onclose={() => (joinCode = null)}>
		<div class="stack">
			<p>Auf dem Pi <code>sudo steckwerk join</code> starten und diesen Code einfügen. Er gilt einmal und bis {joinCode.until} Uhr.</p>
			<textarea readonly rows="5" class="mono" aria-label="Beitrittscode" {...noFill()}>{code}</textarea>
			<div class="buttons">
				<button onclick={() => (joinCode = null)}>Schließen</button>
				{#if navigator.clipboard}
					<button class="primary" onclick={() => navigator.clipboard.writeText(code).then(() => (copied = true))}
						>{copied ? 'Kopiert' : 'Kopieren'}</button
					>
				{/if}
			</div>
		</div>
	</Modal>
{/if}

{#if pinDialog && s}
	<PinDialog agents={s.agents} pin={pinDialog.pin} onclose={() => (pinDialog = null)} />
{/if}

{#if rename}
	<Modal title="Gerät umbenennen" onclose={() => (rename = null)}>
		<form class="stack" onsubmit={saveName}>
			<label class="field">
				<span>Name</span>
				<input bind:value={rename.name} maxlength="80" {...noFill()} />
			</label>
			{#if actions.error}<p class="problem">{actions.error}</p>{/if}
			<div class="buttons">
				<button type="button" onclick={() => (rename = null)}>Abbrechen</button>
				<button class="primary">Speichern</button>
			</div>
		</form>
	</Modal>
{/if}

{#if removing}
	{@const agent = removing}
	<Modal title="{agent.name} entfernen?" onclose={() => (removing = null)}>
		<div class="stack">
			<p>Regeln und Schalter dieses Agenten werden gelöscht. Er braucht danach einen neuen Beitrittscode.</p>
			<div class="buttons">
				<button onclick={() => (removing = null)}>Abbrechen</button>
				<button class="danger" onclick={() => ((removing = null), actions.run(() => api.removeAgent({ agentId: agent.id })))}
					>Entfernen</button
				>
			</div>
		</div>
	</Modal>
{/if}

{#if actions.question}
	{@const q = actions.question}
	<Modal title="Trotzdem ausführen?" onclose={() => (actions.question = null)}>
		<div class="stack">
			<p>{q.text} Ein laufender Druck wäre dann verloren.</p>
			<div class="buttons">
				<button onclick={() => (actions.question = null)}>Abbrechen</button>
				<button class="danger" onclick={() => ((actions.question = null), q.yes())}>Trotzdem</button>
			</div>
		</div>
	</Modal>
{/if}

<style>
	.top {
		background: var(--surface);
		border-bottom: 1px solid var(--line);
	}
	.bar,
	main {
		max-width: 980px;
		margin: 0 auto;
		padding: 12px 20px;
	}
	.bar {
		display: flex;
		flex-wrap: wrap;
		gap: 6px 18px;
		align-items: center;
	}
	h1 {
		font-size: 17px;
	}
	.right {
		display: flex;
		gap: 6px;
		margin-left: auto;
	}
	main {
		display: grid;
		gap: 30px;
		padding-block: 24px 48px;
	}
	header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		margin-bottom: 8px;
	}
	.alert {
		display: flex;
		justify-content: space-between;
		align-items: center;
		padding: 8px 8px 8px 14px;
		border-radius: var(--radius);
		background: var(--bad-bg);
		color: var(--bad);
	}
	.empty,
	.stack {
		display: grid;
		gap: 14px;
	}
	.empty {
		justify-items: start;
		padding: 24px;
	}
	.pin {
		display: grid;
		grid-template-columns: minmax(170px, 1.5fr) minmax(170px, 1.4fr) 1fr 104px;
		gap: 6px 14px;
		align-items: center;
		padding: 11px 14px;
	}
	.pin + .pin {
		border-top: 1px solid var(--line);
	}
	.value {
		display: flex;
		gap: 9px;
		align-items: center;
	}
	.badge {
		padding: 2px 8px;
		border-radius: 6px;
		background: var(--locked-bg);
		color: var(--locked);
		font-size: 13px;
	}
	.events {
		max-height: 340px;
		margin: 0;
		padding: 8px 14px;
		overflow: auto;
		list-style: none;
	}
	.events li {
		padding: 3px 0;
	}
	time {
		display: inline-block;
		min-width: 92px;
	}
	textarea {
		width: 100%;
		padding: 10px;
		border: 1px solid var(--line);
		border-radius: 6px;
		background: var(--raised);
		color: inherit;
		resize: none;
		word-break: break-all;
	}
	.stack input {
		width: 100%;
	}
	.buttons {
		display: flex;
		gap: 8px;
		justify-content: flex-end;
	}
	.version {
		font-size: 13px;
	}
	@media (max-width: 760px) {
		.pin {
			grid-template-columns: 1fr 1fr;
		}
		.right {
			margin-left: 0;
		}
	}
</style>
