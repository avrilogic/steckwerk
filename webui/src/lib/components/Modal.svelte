<script lang="ts">
	import type { Snippet } from 'svelte';

	let { title, onclose, children }: { title: string; onclose: () => void; children: Snippet } = $props();

	let dialog: HTMLDialogElement;
	$effect(() => dialog.showModal());
</script>

<dialog bind:this={dialog} {onclose} aria-labelledby="modal-title">
	<h2 id="modal-title">{title}</h2>
	{@render children()}
</dialog>

<style>
	dialog {
		width: min(480px, calc(100vw - 32px));
		padding: 22px;
		border: 1px solid var(--line);
		border-radius: 12px;
		background: var(--surface);
		color: var(--text);
	}
	dialog::backdrop {
		background: rgb(0 0 0 / 0.45);
	}
	h2 {
		margin-bottom: 14px;
	}
</style>
