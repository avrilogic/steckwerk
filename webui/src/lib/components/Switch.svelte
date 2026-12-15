<script lang="ts">
	let {
		on,
		label,
		disabled = false,
		onchange
	}: { on: boolean; label: string; disabled?: boolean; onchange: (on: boolean) => void } = $props();
</script>

<button type="button" role="switch" aria-checked={on} aria-label={label} {disabled} onclick={() => onchange(!on)}>
	<i></i>
</button>

<style>
	button {
		flex: none;
		display: inline-flex;
		width: 42px;
		min-height: 24px;
		height: 24px;
		padding: 2px;
		border: 0;
		border-radius: 12px;
		background: var(--muted);
		transition: background 0.15s;
	}
	button[aria-checked='true'] {
		background: var(--good);
	}
	i {
		width: 20px;
		height: 20px;
		border-radius: 50%;
		background: var(--surface);
		transition: translate 0.15s;
	}
	button[aria-checked='true'] i {
		translate: 18px;
	}
	@media (prefers-reduced-motion: reduce) {
		button,
		i {
			transition: none;
		}
	}
</style>
