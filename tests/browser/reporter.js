const fs = require('node:fs');
const path = require('node:path');

class RunReporter {
  constructor() {
    this.file = process.env.TILLER_TEST_EVENT_FILE;
    this.total = 0;
    this.loadErrors = 0;
  }

  printsToStdio() {
    return false;
  }

  write(...fields) {
    if (!this.file) return;
    fs.appendFileSync(this.file, fields.map(value =>
      String(value).replaceAll('\t', ' ').replace(/[\r\n]/g, ' ')
    ).join('\t') + '\n');
  }

  source(file) {
    const relative = path.relative(process.cwd(), file).split(path.sep).join('/');
    return relative.startsWith('tests/browser/') ? relative : `tests/browser/${relative}`;
  }

  identity(test) {
    const title = test.titlePath().filter(Boolean).join(' › ');
    return `${this.source(test.location.file)} :: ${title}`;
  }

  onBegin(config, suite) {
    this.total = suite.allTests().length;
  }

  onTestBegin(test) {
    this.write('BEGIN', this.identity(test), this.source(test.location.file));
  }

  onStdOut(chunk, test) {
    this.write('NOTE', test ? this.identity(test) : '[playwright]', chunk.toString().trimEnd());
  }

  onStdErr(chunk, test) {
    this.write('NOTE', test ? this.identity(test) : '[playwright]', chunk.toString().trimEnd());
  }

  onTestEnd(test, result) {
    const identity = this.identity(test);
    if (result.status === 'interrupted') return;
    const status = result.status === 'skipped' ? 'SKIP' :
      result.status === test.expectedStatus ? 'PASS' : 'FAIL';
    if (status === 'FAIL') {
      for (const error of result.errors) {
        const location = error.location || test.location;
        const message = (error.message || error.value || 'test failed').split('\n')[0];
        this.write('ASSERT', identity,
          `${this.source(location.file)}:${location.line || test.location.line}: ${message}`);
        if (error.stack) {
          for (const line of error.stack.split('\n')) this.write('FRAME', identity, line);
        }
      }
    }
    this.write('TEST', status, identity, result.duration);
  }

  onError(error) {
    const location = error.location;
    const source = location?.file ? this.source(location.file) : '';
    const identity = source ? `${source} :: [load]` : '[playwright]/[load]';
    this.write('BEGIN', identity, source);
    const stack = error.stack || error.message || String(error);
    for (const line of stack.split('\n')) {
      if (source && line.includes(path.basename(source))) this.write('FRAME', identity, line);
    }
    this.write('NOTE', identity, stack);
    this.write('TEST', 'CRASH', identity, 0);
    this.loadErrors += 1;
  }

  onEnd() {
    this.write('SUMMARY', this.total + this.loadErrors);
  }
}

module.exports = RunReporter;
