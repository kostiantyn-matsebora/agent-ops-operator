import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'

// The module's own suites, run on their own: jsdom, the SDK resolved from the workspace.
export default defineConfig({
  plugins: [react()],
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test-setup.ts'],
    coverage: { include: ['src/**'] },
    // A CSS module keeps its authored class names under test, so a suite can select what a page
    // draws by name. Its rules are not applied: jsdom does no layout, and a rule that hides a
    // control at one width would hide it from a suite that never sets one.
    // A suite that reads the stylesheet as text asks for it by name (`?inline`).
    css: { include: [/[?]inline/], modules: { classNameStrategy: 'non-scoped' } },
  },
})
