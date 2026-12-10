// jsdom has no matchMedia/canvas, so @xterm/xterm cannot open there. Terminal
// tests swap in this stand-in, which records what the page writes and lets a
// test type into the "terminal" through onData.
type Listener<T> = (v: T) => void;

export class Terminal {
  static instances: Terminal[] = [];
  cols = 100;
  rows = 30;
  written: string[] = [];
  private dataListeners: Listener<string>[] = [];
  private resizeListeners: Listener<{ cols: number; rows: number }>[] = [];

  constructor() {
    Terminal.instances.push(this);
  }
  loadAddon() {}
  open() {}
  focus() {}
  reset() {
    this.written = [];
  }
  dispose() {}
  write(data: string | Uint8Array) {
    this.written.push(typeof data === 'string' ? data : new TextDecoder().decode(data));
  }
  writeln(data: string) {
    this.write(data + '\r\n');
  }
  onData(fn: Listener<string>) {
    this.dataListeners.push(fn);
    return { dispose: () => { this.dataListeners = this.dataListeners.filter(l => l !== fn); } };
  }
  onResize(fn: Listener<{ cols: number; rows: number }>) {
    this.resizeListeners.push(fn);
    return { dispose: () => { this.resizeListeners = this.resizeListeners.filter(l => l !== fn); } };
  }
  // Test helpers.
  type(data: string) {
    this.dataListeners.forEach(l => l(data));
  }
  resize(cols: number, rows: number) {
    this.cols = cols;
    this.rows = rows;
    this.resizeListeners.forEach(l => l({ cols, rows }));
  }
}

export class FitAddon {
  fit() {}
}
