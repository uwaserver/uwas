import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router';
import { ThemeProvider } from './hooks/useTheme';
import { restoreBrandColor } from './lib/brandColor';
import './index.css';
import App from './App.tsx';

restoreBrandColor();

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <ThemeProvider>
      <BrowserRouter basename="/_uwas/dashboard">
        <App />
      </BrowserRouter>
    </ThemeProvider>
  </StrictMode>,
);
