/**
 * Small Server-Sent Events parser for fetch() streams.
 *
 * Handles comments (heartbeats), event/id/data fields, multi-line data,
 * CRLF/LF/CR line endings, arbitrary chunk boundaries and a final flush.
 * It is intentionally free of browser APIs so it can be tested with node.
 */
export class SSEParser {
  constructor() {
    this.buffer = '';
    this.eventName = '';
    this.id = '';
    this.dataLines = [];
  }

  /**
   * Feed a decoded chunk from the response body. Returns the events completed
   * by this chunk (possibly none).
   */
  feed(chunk) {
    if (chunk == null) return [];
    const events = [];
    this.buffer += String(chunk);

    let cursor = 0;
    while (cursor < this.buffer.length) {
      const lineEnd = findLineEnd(this.buffer, cursor);
      if (!lineEnd) break;
      this.processLine(lineEnd.line, events);
      cursor = lineEnd.nextIndex;
    }
    if (cursor > 0) {
      this.buffer = this.buffer.slice(cursor);
    }
    return events;
  }

  /**
   * Flush at end of stream. Dispatches a pending event even if the stream
   * ended without the usual trailing blank line.
   */
  end() {
    const events = [];
    if (this.buffer.length > 0) {
      const line = this.buffer.endsWith('\r') ? this.buffer.slice(0, -1) : this.buffer;
      this.buffer = '';
      this.processLine(line, events);
    }
    this.dispatch(events);
    return events;
  }

  processLine(line, events) {
    if (line === '') {
      this.dispatch(events);
      return;
    }
    // Lines beginning with ':' are comments (e.g. ": ping" heartbeats).
    if (line.startsWith(':')) return;

    const colon = line.indexOf(':');
    let field = line;
    let value = '';
    if (colon !== -1) {
      field = line.slice(0, colon);
      value = line.slice(colon + 1);
      if (value.startsWith(' ')) value = value.slice(1);
    }

    if (field === 'event') {
      this.eventName = value;
    } else if (field === 'id') {
      this.id = value;
    } else if (field === 'data') {
      this.dataLines.push(value);
    }
    // Unknown fields (and retry) are ignored.
  }

  dispatch(events) {
    if (this.dataLines.length > 0) {
      events.push({
        id: this.id || null,
        event: this.eventName || 'message',
        data: this.dataLines.join('\n'),
      });
    }
    this.eventName = '';
    this.id = '';
    this.dataLines = [];
  }
}

/**
 * Returns the line ending a line starting at `from`, or null when the line is
 * not complete yet. A trailing '\r' is held back so CRLF split across chunks
 * is treated as one line ending.
 */
function findLineEnd(buffer, from) {
  for (let i = from; i < buffer.length; i += 1) {
    const char = buffer[i];
    if (char === '\n') {
      return { line: buffer.slice(from, i), nextIndex: i + 1 };
    }
    if (char === '\r') {
      if (i + 1 >= buffer.length) return null;
      const nextIndex = buffer[i + 1] === '\n' ? i + 2 : i + 1;
      return { line: buffer.slice(from, i), nextIndex };
    }
  }
  return null;
}

export function createSSEParser() {
  return new SSEParser();
}
