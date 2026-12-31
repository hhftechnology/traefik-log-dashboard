// Loaded with `node -r` in front of the dashboard server during baseline
// captures only. It does not change the application:
// - every server socket listens on 127.0.0.1, whatever host the app asks for;
// - when BASELINE_NOW is set, the clock starts at that instant and then runs
//   normally, so time windows over the fixed fixtures always match. The
//   default instant leaves several minutes of margin at both ends of the
//   60-minute windows the captures use.
'use strict';
const net = require('net');

const originalListen = net.Server.prototype.listen;
net.Server.prototype.listen = function listen(...args) {
  if (typeof args[0] === 'number' || (typeof args[0] === 'string' && /^\d+$/.test(args[0]))) {
    const port = args[0];
    const callback = args.find((arg) => typeof arg === 'function');
    return originalListen.call(this, { port: Number(port), host: '127.0.0.1' }, callback);
  }
  if (args[0] && typeof args[0] === 'object' && 'port' in args[0]) {
    args[0] = { ...args[0], host: '127.0.0.1' };
  }
  return originalListen.apply(this, args);
};

if (process.env.BASELINE_NOW) {
  const target = Date.parse(process.env.BASELINE_NOW);
  if (Number.isNaN(target)) {
    throw new Error(`BASELINE_NOW is not a date: ${process.env.BASELINE_NOW}`);
  }
  const RealDate = Date;
  const offset = target - RealDate.now();
  // A function rather than a class, so Date() called without new still works.
  function BaselineDate(...args) {
    if (!new.target) {
      return new RealDate(RealDate.now() + offset).toString();
    }
    return args.length === 0 ? new RealDate(RealDate.now() + offset) : new RealDate(...args);
  }
  Object.setPrototypeOf(BaselineDate, RealDate);
  BaselineDate.prototype = RealDate.prototype;
  BaselineDate.now = () => RealDate.now() + offset;
  globalThis.Date = BaselineDate;
}
