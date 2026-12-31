import React from 'react';
import ReactDOM from 'react-dom/client';
// YADS fonts, bundled with the app: Inter for text, Geist Mono for code.
import '@fontsource/inter/400.css';
import '@fontsource/inter/600.css';
import '@fontsource/inter/700.css';
import '@fontsource-variable/geist-mono';
import '@/assets/globals.css';
import App from './App';
import { themeStore } from '@/utils/stores/theme-store';

// Apply the stored or system theme before the first render, so a dark page
// never flashes light.
themeStore().start();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>
);
