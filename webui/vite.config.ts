import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vitest/config';

// The server's web address; `npm run dev` forwards the API there.
const backend = process.env.STECKWERK_BACKEND ?? 'http://localhost:7242';

export default defineConfig({
	plugins: [
		sveltekit({
			preprocess: vitePreprocess(),
			// A pure SPA: the Go binary serves build/ and falls back to index.html.
			adapter: adapter({ pages: 'build', assets: 'build', fallback: 'index.html', strict: true })
		})
	],
	server: { proxy: { '/steckwerk.v1.': { target: backend, changeOrigin: false } } },
	test: { include: ['src/**/*.test.ts'] }
});
