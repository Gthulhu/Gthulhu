import assert from 'node:assert/strict';
import test from 'node:test';
import { SSEParser } from './sseParser.js';

test('parses id, event and data fields', () => {
  const parser = new SSEParser();
  const events = parser.feed(
    'id: 01J-42\nevent: scheduler.restarted\ndata: {"v":1,"data":{"restartCount":7}}\n\n'
  );
  assert.deepEqual(events, [{
    id: '01J-42',
    event: 'scheduler.restarted',
    data: '{"v":1,"data":{"restartCount":7}}',
  }]);
});

test('ignores heartbeat comments and unknown fields', () => {
  const parser = new SSEParser();
  assert.deepEqual(parser.feed(': ping\n\n'), []);
  assert.deepEqual(parser.feed('retry: 5000\n: keep alive\n'), []);
  assert.deepEqual(parser.feed('event: scheduler.status\ndata: {"ok":true}\n\n'), [{
    id: null,
    event: 'scheduler.status',
    data: '{"ok":true}',
  }]);
});

test('joins multi-line data with newlines', () => {
  const parser = new SSEParser();
  const events = parser.feed('event: multi\ndata: line one\ndata: line two\ndata:  indented\n\n');
  assert.equal(events.length, 1);
  assert.equal(events[0].data, 'line one\nline two\n indented');
});

test('accepts LF, CRLF and CR line endings', () => {
  const parser = new SSEParser();
  const events = parser.feed(
    'event: a\r\ndata: crlf\r\n\r\nevent: b\ndata: lf\n\nevent: c\rdata: cr\r\r'
  );
  events.push(...parser.end());
  assert.deepEqual(events.map((e) => [e.event, e.data]), [
    ['a', 'crlf'],
    ['b', 'lf'],
    ['c', 'cr'],
  ]);
});

test('handles chunks split anywhere, including inside CRLF', () => {
  const parser = new SSEParser();
  const chunks = [
    ': pi',
    'ng\r',
    '\nevent: node.readiness\r\nid: n-1\r',
    '\ndata: {"v":1,"nodeId":"node-1",',
    '"data":{"status":"NotReady"}}\r\n',
    '\r',
    '\nevent: resource.changed\ndata: {"v":1,"data":{"resource":"intents"}}\n',
    '\n',
  ];
  const events = [];
  for (const chunk of chunks) {
    events.push(...parser.feed(chunk));
  }
  assert.equal(events.length, 2);
  assert.equal(events[0].id, 'n-1');
  assert.equal(events[0].event, 'node.readiness');
  assert.equal(JSON.parse(events[0].data).data.status, 'NotReady');
  assert.equal(events[1].event, 'resource.changed');
});

test('flushes a pending event at end of stream', () => {
  const parser = new SSEParser();
  assert.deepEqual(parser.feed('event: snapshot\ndata: {"v":1}'), []);
  const events = parser.end();
  assert.deepEqual(events, [{
    id: null,
    event: 'snapshot',
    data: '{"v":1}',
  }]);
  assert.deepEqual(parser.end(), []);
});

test('defaults event name to message and consumes the event fields after dispatch', () => {
  const parser = new SSEParser();
  const events = parser.feed('id: 1\ndata: first\n\ndata: second\n\n');
  assert.deepEqual(events.map((e) => [e.id, e.event, e.data]), [
    ['1', 'message', 'first'],
    [null, 'message', 'second'],
  ]);
});
