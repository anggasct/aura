import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { AstralOverlayHud } from './features/astral/AstralOverlayHud';

const rootEl = document.getElementById('overlay-root');
if (rootEl) {
  createRoot(rootEl).render(
    <StrictMode>
      <AstralOverlayHud />
    </StrictMode>,
  );
}
