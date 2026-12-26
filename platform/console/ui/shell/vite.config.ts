import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import istanbul from 'vite-plugin-istanbul'

// The one Node global this file reads. The app's tsconfig loads no Node types, on purpose.
declare const process: { env: Record<string, string | undefined> }

// The build emits into `dist` (ui/shell/dist), which the frontend image copies to
// internal/webserve/dist for the frontend server's `go:embed all:dist`. npm exists at BUILD time only, inside this module and
// its image — no other module and not the manager gains a build step.
export default defineConfig({
  plugins: [
    react(),
    // THE MOCKED BROWSER SUITE'S COVERAGE, and only that: with E2E_COVERAGE=1 the build counts what runs
    // (e2e/support/coverage.ts collects it). A production build never sets it.
    ...(process.env.E2E_COVERAGE === '1'
      ? [istanbul({ include: 'src/**/*', exclude: ['**/*.test.*', '**/node_modules/**'], extension: ['.ts', '.tsx'], requireEnv: false, forceBuildInstrument: true })]
      : []),
  ],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    // Deterministic chunking keeps the embedded asset set small and stable:
    // PatternFly and the topology's layout engines are large and change
    // rarely, so splitting them keeps an ordinary UI edit from re-emitting
    // everything.
    rollupOptions: {
      output: {
        manualChunks: {
          patternfly: ['@patternfly/react-core', '@patternfly/react-table', '@patternfly/react-icons'],
          topology: ['dagre', 'webcola', 'd3-force'],
          // PF Charts v8 exports only subpaths — the bare specifier has no
          // entry point, and naming it here fails the build rather than the
          // import.
          charts: ['@patternfly/react-charts/victory'],
          // Syntax grammars change only when a language is added, which is
          // roughly never — while app code changes every release. In the main
          // chunk they would be re-downloaded on every deploy despite being
          // byte-identical, because the hash covers the whole chunk.
          //
          // Split out, they keep their hash across app changes and stay in the
          // browser cache, where `immutable` already promised they would.
          highlight: ['rehype-highlight', 'highlight.js'],
        },
      },
    },
  },
  server: {
    // `npm run dev` proxies to a console running locally, or one you have
    // port-forwarded to 8080. Hardcoded rather than read from the environment so
    // this file needs no Node types.
    proxy: {
      '/api': { target: 'http://localhost:8080', changeOrigin: true },
      '/healthz': { target: 'http://localhost:8080' },
    },
  },
})
