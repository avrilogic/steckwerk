<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import type { Timestamp } from '@bufbuild/protobuf/wkt';
	import { api } from '#lib/api.js';
	import { lang, setLang, t, type Lang } from '#lib/i18n.svelte.js';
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

	let joinCode = $state<{ code: string; expires?: Timestamp } | null>(null);
	let copied = $state(false);
	let pinDialog = $state<{ pin: Pin | null } | null>(null);
	let rename = $state<{ agent: Agent; device: Device; name: string } | null>(null);
	let removing = $state<Agent | null>(null);

	async function addAgent() {
		await actions.run(async () => {
			const r = await api.createJoinCode({});
			copied = false;
			joinCode = { code: r.code, expires: r.expires };
		});
	}

	/** The language is set for the whole installation; the page follows at once. */
	function chooseLang(value: Lang) {
		if (value === lang()) return;
		setLang(value);
		void actions.run(() => api.setLanguage({ language: value }));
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
				<span class="dot bad">{t('Server not reachable, still trying', 'Server nicht erreichbar, versuche es weiter')}</span>
			{:else}
				<span class="dot {online === s.agents.length ? 'good' : 'bad'}"
					>{s.agents.length === 1
						? t(`${online} of 1 agent connected`, `${online} von 1 Agent verbunden`)
						: t(`${online} of ${s.agents.length} agents connected`, `${online} von ${s.agents.length} Agenten verbunden`)}</span
				>
			{/if}
			{#if s.printer === PrinterState.BUSY}
				<span class="dot locked">{t('Printer is printing, switching locked', 'Drucker druckt, Schalten gesperrt')}</span>
			{:else if s.printer === PrinterState.FREE}
				<span class="dot muted">{t('Printer is not printing', 'Drucker druckt nicht')}</span>
			{:else if s.printer === PrinterState.UNKNOWN}
				<span class="dot locked">{t('Moonraker is not responding', 'Moonraker antwortet nicht')}</span>
			{/if}
			<span class="right">
				<span class="lang" role="group" aria-label={t('Language', 'Sprache')}>
					<button aria-pressed={lang() === 'en'} onclick={() => chooseLang('en')}>EN</button>
					<button aria-pressed={lang() === 'de'} onclick={() => chooseLang('de')}>DE</button>
				</span>
				<button onclick={addAgent}>{t('Add agent', 'Agent hinzufügen')}</button>
				<button class="plain" onclick={logout}>{t('Sign out', 'Abmelden')}</button>
			</span>
		{/if}
	</div>
</div>

<main>
	{#if actions.error && !pinDialog && !rename}
		<p class="alert" role="alert">
			{actions.error}
			<button class="plain" aria-label={t('Dismiss message', 'Meldung schließen')} onclick={() => (actions.error = '')}>✕</button>
		</p>
	{/if}

	{#if !s}
		<p class="muted">{live.problem || t('Loading…', 'Lade …')}</p>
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
				<h2>{t('No Raspberry Pi connected yet', 'Noch kein Raspberry Pi verbunden')}</h2>
				<p class="muted">{t('Create a join code and enter it on the Pi.', 'Erzeuge einen Beitrittscode und gib ihn auf dem Pi ein.')}</p>
				<button class="primary" onclick={addAgent}>{t('Add agent', 'Agent hinzufügen')}</button>
			</section>
		{/each}

		{#if s.agents.length}
			<section>
				<header>
					<h2>{t('Switches', 'Schalter')}</h2>
					<button onclick={() => ((actions.error = ''), (pinDialog = { pin: null }))}>{t('New switch', 'Neuer Schalter')}</button>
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
								<span class:muted={!known}>{known ? (on ? t('on', 'an') : t('off', 'aus')) : t('unknown', 'unbekannt')}</span>
								{#if pinLocked}<span class="badge">{t('locked, printing', 'gesperrt, druckt')}</span>{/if}
							</div>
							<span class="problem">{pin.problem}</span>
							<button onclick={() => ((actions.error = ''), (pinDialog = { pin }))}>{t('Edit', 'Bearbeiten')}</button>
						</div>
					{:else}
						<p class="pin muted">{t('No GPIO set up yet.', 'Noch kein GPIO eingerichtet.')}</p>
					{/each}
				</div>
			</section>

			<section>
				<header><h2>{t('Events', 'Ereignisse')}</h2></header>
				<ol class="panel events">
					{#each s.events as e, i (i)}
						<li class:problem={e.problem}><time class="muted">{clock(e.time)}</time> {e.text}</li>
					{:else}
						<li class="muted">{t('Nothing has happened since the server started.', 'Seit dem Start des Servers ist nichts passiert.')}</li>
					{/each}
				</ol>
			</section>
		{/if}
		<p class="muted version">Version {s.version}</p>
	{/if}
</main>

{#if joinCode}
	{@const code = joinCode.code}
	{@const until = clock(joinCode.expires)}
	<Modal title={t('Add agent', 'Agent hinzufügen')} onclose={() => (joinCode = null)}>
		<div class="stack">
			<p>
				{t('On the Pi, run', 'Auf dem Pi')} <code>sudo steckwerk join</code>
				{t(
					`and paste this code. It can be used once, until ${until}.`,
					`starten und diesen Code einfügen. Er gilt einmal und bis ${until} Uhr.`
				)}
			</p>
			<textarea readonly rows="5" class="mono" aria-label={t('Join code', 'Beitrittscode')} {...noFill()}>{code}</textarea>
			<div class="buttons">
				<button onclick={() => (joinCode = null)}>{t('Close', 'Schließen')}</button>
				{#if navigator.clipboard}
					<button class="primary" onclick={() => navigator.clipboard.writeText(code).then(() => (copied = true))}
						>{copied ? t('Copied', 'Kopiert') : t('Copy', 'Kopieren')}</button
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
	<Modal title={t('Rename device', 'Gerät umbenennen')} onclose={() => (rename = null)}>
		<form class="stack" onsubmit={saveName}>
			<label class="field">
				<span>Name</span>
				<input bind:value={rename.name} maxlength="80" {...noFill()} />
			</label>
			{#if actions.error}<p class="problem">{actions.error}</p>{/if}
			<div class="buttons">
				<button type="button" onclick={() => (rename = null)}>{t('Cancel', 'Abbrechen')}</button>
				<button class="primary">{t('Save', 'Speichern')}</button>
			</div>
		</form>
	</Modal>
{/if}

{#if removing}
	{@const agent = removing}
	<Modal title={t(`Remove ${agent.name}?`, `${agent.name} entfernen?`)} onclose={() => (removing = null)}>
		<div class="stack">
			<p>
				{t(
					"This agent's rules and switches will be deleted. It will need a new join code afterwards.",
					'Regeln und Schalter dieses Agenten werden gelöscht. Er braucht danach einen neuen Beitrittscode.'
				)}
			</p>
			<div class="buttons">
				<button onclick={() => (removing = null)}>{t('Cancel', 'Abbrechen')}</button>
				<button class="danger" onclick={() => ((removing = null), actions.run(() => api.removeAgent({ agentId: agent.id })))}
					>{t('Remove', 'Entfernen')}</button
				>
			</div>
		</div>
	</Modal>
{/if}

{#if actions.question}
	{@const q = actions.question}
	<Modal title={t('Proceed anyway?', 'Trotzdem ausführen?')} onclose={() => (actions.question = null)}>
		<div class="stack">
			<p>{q.text} {t('A running print would then be lost.', 'Ein laufender Druck wäre dann verloren.')}</p>
			<div class="buttons">
				<button onclick={() => (actions.question = null)}>{t('Cancel', 'Abbrechen')}</button>
				<button class="danger" onclick={() => ((actions.question = null), q.yes())}>{t('Proceed anyway', 'Trotzdem')}</button>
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
	.lang {
		display: flex;
		margin-right: 6px;
	}
	.lang button {
		position: relative;
		padding-inline: 9px;
		color: var(--muted);
		font-size: 13px;
		letter-spacing: 0.04em;
	}
	.lang button:first-child {
		border-radius: 6px 0 0 6px;
	}
	.lang button + button {
		margin-left: -1px;
		border-radius: 0 6px 6px 0;
	}
	.lang button[aria-pressed='true'] {
		z-index: 1;
		background: var(--raised);
		color: var(--text);
		font-weight: 600;
	}
	.lang button:hover {
		z-index: 2;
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
