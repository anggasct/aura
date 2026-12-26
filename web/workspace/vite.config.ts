import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';

const WORKSPACE_ROOT = fileURLToPath(new URL('.', import.meta.url));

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

function stripLegacyKatexFonts(): Plugin {
  return {
    name: 'strip-legacy-katex-fonts',
    enforce: 'pre',
    transform(code, id) {
      if (!id.replace(/\\/g, '/').endsWith('katex/dist/katex.min.css')) {
        return null;
      }
      const next = code
        .replace(/@font-face\{[^}]*KaTeX_Fraktur[^}]*\}/g, '')
        .replace(
          /,url\(fonts\/KaTeX_[^)]+\.(?:woff|ttf)\)\s*format\("[^"]+"\)/g,
          '',
        );
      return { code: next, map: null };
    },
  };
}

export default defineConfig({
  plugins: [react(), stripLegacyKatexFonts(), preserveDistGitkeep()],
  base: '/',
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
    assetsInlineLimit: (filePath: string) => (filePath.endsWith('.woff2') ? false : undefined),
    rollupOptions: {
      input: {
        main: path.resolve(WORKSPACE_ROOT, 'index.html'),
        overlay: path.resolve(WORKSPACE_ROOT, 'overlay.html'),
      },
    },
  },
});
