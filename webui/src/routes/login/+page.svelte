<script lang="ts">
	import { goto } from '$app/navigation';
	import { api, errorText } from '#lib/api.js';
	import { t } from '#lib/i18n.svelte.js';
	import { noFill } from '#lib/no-fill.js';

	let password = $state('');
	let error = $state('');
	let busy = $state(false);

	async function login(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			await api.login({ password });
			await goto('/');
		} catch (err) {
			error = errorText(err);
		} finally {
			busy = false;
		}
	}
</script>

<main>
	<form class="panel" onsubmit={login}>
		<h2>steckwerk</h2>
		<label class="field">
			<span>{t('Password', 'Passwort')}</span>
			<!-- svelte-ignore a11y_autofocus -->
			<input type="password" bind:value={password} required autofocus {...noFill({ type: 'password', autocomplete: 'current-password' })} />
		</label>
		{#if error}<p class="problem" role="alert">{error}</p>{/if}
		<button class="primary" disabled={busy}>{busy ? t('Checking…', 'Prüfe …') : t('Sign in', 'Anmelden')}</button>
	</form>
</main>

<style>
	main {
		display: grid;
		place-items: center;
		min-height: 90vh;
		padding: 16px;
	}
	form {
		display: grid;
		gap: 16px;
		width: min(340px, 100%);
		padding: 24px;
	}
</style>
