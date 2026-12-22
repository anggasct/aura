import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';

function preserveDistGitkeep(): Plugin {
  let outDir = fileURLToPath(new URL('./dist', import.meta.url));
  return {
    name: 'preserve-dist-gitkeep',
    apply: 'build',
    configResolved(config) {
      outDir = path.resolve(config.root, config.build.outDir);
    },
    closeBundle() {
      fs.mkdirSync(outDir, { recursive: true });
      fs.writeFileSync(path.join(outDir, '.gitkeep'), '');
    },
  };
}

export default defineConfig({
  plugins: [react(), preserveDistGitkeep()],
  base: '/',
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
    assetsInlineLimit: 4096,
  },
});
