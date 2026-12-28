import { defineConfig } from 'vitest/config'

export default defineConfig({
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test-setup.ts'],
    coverage: { include: ['src/**'] },
    // The kit's stylesheet is real under test: a suite may read what a rule says (`?raw`).
    css: true,
  },
})
