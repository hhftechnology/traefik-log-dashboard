// A worker that only answers pings. It exists so the production build
// proves that module workers are bundled and their URLs carry the base path.
self.addEventListener('message', (event: MessageEvent) => {
  if (event.data === 'ping') {
    self.postMessage('pong');
  }
});

export {};
