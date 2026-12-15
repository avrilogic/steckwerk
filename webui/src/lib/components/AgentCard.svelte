<script lang="ts">
	import { api } from '#lib/api.js';
	import { actions } from '#lib/live.svelte.js';
	import { hexId, since } from '#lib/format.js';
	import { changeFor, choiceOf, choices, type Choice } from '#lib/rules.js';
	import { LinkState, type Agent, type Device, type Rule } from '#lib/gen/steckwerk/v1/control_pb.js';
	import Switch from './Switch.svelte';

	let {
		agent,
		rules,
		locked,
		onrename,
		onremove
	}: {
		agent: Agent;
		rules: Rule[];
		locked: boolean;
		onrename: (device: Device) => void;
		onremove: () => void;
	} = $props();

	const devices = $derived(agent.devices.filter((d) => !d.usb!.protectedReason));
	const kept = $derived(agent.devices.filter((d) => d.usb!.protectedReason));

	async function choose(device: Device, choice: Choice) {
		const { remove, set } = changeFor(agent.id, device, rules, choice);
		await actions.run(async () => {
			await api.setRule({ rule: set });
			for (const ruleId of remove) await api.deleteRule({ ruleId });
		});
	}
</script>

<section>
	<header>
		<h2>{agent.name}</h2>
		{#if agent.online}
			<span class="dot good">verbunden</span>
			<span class="muted">{agent.address}, {since(agent.since)}</span>
		{:else}
			<span class="dot bad">nicht verbunden</span>
			<span class="muted">{since(agent.since)}</span>
		{/if}
		<span class="auto">
			Neue Geräte automatisch
			<Switch
				on={agent.autoNew}
				label="Neue Geräte automatisch verbinden"
				onchange={(autoNew) => actions.run(() => api.setAutoNew({ agentId: agent.id, autoNew }))}
			/>
		</span>
	</header>

	<div class="panel" class:stale={!agent.online}>
		{#each devices as d (d.usb!.busId)}
			{@const usb = d.usb!}
			{@const connected = d.link === LinkState.CONNECTED}
			<div class="row">
				<div>
					<button class="name plain" title="Umbenennen" onclick={() => onrename(d)}>{d.name}</button>
					<div class="mono muted">{hexId(usb.vendorId, usb.productId)} an {usb.busId}</div>
				</div>
				<div>
					{#if connected}
						<span class="dot good">verbunden</span>
						<div class="muted">
							{#if d.nodes.length}<span class="mono">{d.nodes.join(' ')}</span>{:else}{since(d.since)}{/if}
						</div>
					{:else if d.link === LinkState.CONNECTING}
						<span class="dot muted">verbindet …</span>
					{:else if d.link === LinkState.FOREIGN}
						<span class="dot locked">anderweitig verbunden</span>
						<div class="muted">z. B. über die alten Skripte</div>
					{:else}
						<span class="dot muted">am Pi</span>
						{#if d.problem}<div class="problem">{d.problem}</div>
						{:else if usb.video}<div class="muted">Kamera, hohe Last</div>{/if}
					{/if}
				</div>
				<select
					aria-label="Regel für {d.name}"
					value={choiceOf(d, rules)}
					onchange={(e) => choose(d, e.currentTarget.value as Choice)}
				>
					{#each choices as c (c.value)}<option value={c.value}>{c.label}</option>{/each}
				</select>
				<div class="act">
					{#if connected}
						<button
							disabled={locked}
							title={locked ? 'Gesperrt, solange gedruckt wird' : undefined}
							onclick={() => actions.run((force) => api.disconnectUsb({ agentId: agent.id, busId: usb.busId, force }))}
							>Lösen</button
						>
					{:else}
						<button
							disabled={!agent.online ||
								d.link === LinkState.CONNECTING ||
								d.link === LinkState.FOREIGN ||
								choiceOf(d, rules) === 'never'}
							onclick={() => actions.run(() => api.connectUsb({ agentId: agent.id, busId: usb.busId }))}>Verbinden</button
						>
					{/if}
				</div>
			</div>
		{:else}
			<p class="row muted">Kein Gerät eingesteckt.</p>
		{/each}
		{#if kept.length}
			<details class="row-like">
				<summary class="muted">{kept.length === 1 ? '1 Gerät gehört' : `${kept.length} Geräte gehören`} dem Pi und bleiben dort</summary>
				<ul>
					{#each kept as d (d.usb!.busId)}
						<li>
							<span class="mono">{hexId(d.usb!.vendorId, d.usb!.productId)} an {d.usb!.busId}</span>: {d.usb!.protectedReason}
						</li>
					{/each}
				</ul>
			</details>
		{/if}
	</div>
	{#if !agent.online}
		<p class="foot muted">
			Verbundene Geräte laufen weiter, auch ohne Agent. <button class="plain danger" onclick={onremove}>Agent entfernen</button>
		</p>
	{/if}
</section>

<style>
	header {
		display: flex;
		flex-wrap: wrap;
		gap: 4px 14px;
		align-items: baseline;
		margin-bottom: 8px;
	}
	.auto {
		display: inline-flex;
		gap: 8px;
		align-items: center;
		margin-left: auto;
	}
	.row {
		display: grid;
		grid-template-columns: minmax(170px, 1.5fr) minmax(170px, 1.4fr) 200px 104px;
		gap: 6px 14px;
		align-items: center;
		padding: 11px 14px;
	}
	.row + .row,
	.row-like {
		border-top: 1px solid var(--line);
	}
	.row-like {
		padding: 10px 14px;
	}
	.row-like ul {
		margin: 6px 0 0;
		padding-left: 18px;
	}
	.name {
		min-height: 0;
		padding: 0;
		font-weight: 600;
		white-space: normal;
		text-align: left;
	}
	.name:hover {
		text-decoration: underline;
	}
	.act button {
		width: 100%;
	}
	.stale .row {
		opacity: 0.7;
	}
	.foot {
		margin-top: 6px;
	}
	@media (max-width: 760px) {
		.row {
			grid-template-columns: 1fr 1fr;
		}
		.auto {
			margin-left: 0;
		}
	}
</style>
