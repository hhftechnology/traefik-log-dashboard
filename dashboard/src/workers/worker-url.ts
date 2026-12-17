// Proves that a module worker URL builds with the configured base path
// (worker.format 'es'). The map renderer will start its worker from here.
import workerUrl from './noop.worker.ts?worker&url';

export const noopWorkerUrl: string = workerUrl;
