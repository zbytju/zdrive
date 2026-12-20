import assert from 'node:assert/strict';
import http from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { CryptoChannel, HEADER_TS, HEADER_NONCE, HEADER_SIG, HEADER_ENC, ENC_SCHEME } from './crypto.mjs';
import { DriveAdminClient } from './client.mjs';
import { handleJsonRpcMessage } from './index.mjs';

const TEST_SECRET = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';
const TEST_ADMIN_PATH = '/_adm_test1234567890abcdef';

test('CryptoChannel key derivation, HMAC signature, AES-256-GCM & AAD tamper rejection', () => {
  const ch = new CryptoChannel(TEST_SECRET);
  const urlPath = `${TEST_ADMIN_PATH}/rpc`;
  const plaintext = Buffer.from(JSON.stringify({ action: 'status', params: {} }), 'utf8');

  const sealed = ch.sealRequest('POST', urlPath, plaintext);
  const ts = sealed.headers[HEADER_TS];
  const nonce = sealed.headers[HEADER_NONCE];
  const sig = sealed.headers[HEADER_SIG];

  assert.equal(nonce.length, 32);
  assert.equal(sig.length, 64);
  assert.equal(ch.verifyRequest('POST', urlPath, ts, nonce, sig, sealed.body), true);

  // Tampering with URL path breaks HMAC verification
  assert.equal(ch.verifyRequest('POST', '/wrong/path', ts, nonce, sig, sealed.body), false);

  // Decrypt succeeds with matching REQ AAD
  const reqAAD = ch.buildAAD('REQ', 'POST', urlPath, ts, nonce);
  const decrypted = ch.decrypt(sealed.body, reqAAD);
  assert.deepEqual(decrypted, plaintext);

  // Decrypt fails with wrong AAD (e.g. RESP AAD or different path)
  assert.throws(() => ch.decrypt(sealed.body, sealed.respAAD));

  // Tampering 1 byte of ciphertext fails GCM auth tag
  const corrupted = Buffer.from(sealed.body);
  corrupted[corrupted.length - 1] ^= 0xff;
  assert.throws(() => ch.decrypt(corrupted, reqAAD));
});

test('MCP Server JSON-RPC end-to-end with encrypted HTTP mock matching Go wire protocol', async () => {
  const serverCrypto = new CryptoChannel(TEST_SECRET);
  const seenNonces = new Set();
  const memFiles = new Map();
  const memTrash = new Map();

  const mockServer = http.createServer((req, res) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const rawBody = Buffer.concat(chunks);
      if (req.method !== 'POST' || !req.url.startsWith(`${TEST_ADMIN_PATH}/`)) {
        res.writeHead(404);
        res.end();
        return;
      }

      const ts = req.headers[HEADER_TS.toLowerCase()];
      const nonce = req.headers[HEADER_NONCE.toLowerCase()];
      const sig = req.headers[HEADER_SIG.toLowerCase()];

      if (!serverCrypto.verifyRequest('POST', req.url, ts, nonce, sig, rawBody) || seenNonces.has(nonce)) {
        res.writeHead(404);
        res.end();
        return;
      }
      seenNonces.add(nonce);

      const reqAAD = serverCrypto.buildAAD('REQ', 'POST', req.url, ts, nonce);
      const respAAD = serverCrypto.buildAAD('RESP', 'POST', req.url, ts, nonce);
      let plain;
      try {
        plain = serverCrypto.decrypt(rawBody, reqAAD);
      } catch {
        res.writeHead(404);
        res.end();
        return;
      }

      const sub = req.url.slice(TEST_ADMIN_PATH.length);
      const sendEnc = (buf) => {
        const enc = serverCrypto.encrypt(buf, respAAD);
        res.writeHead(200, {
          'Content-Type': 'application/octet-stream',
          [HEADER_ENC]: ENC_SCHEME,
        });
        res.end(enc);
      };

      if (sub === '/rpc') {
        const { action, params } = JSON.parse(plain.toString('utf8'));
        if (action === 'status') {
          return sendEnc(Buffer.from(JSON.stringify({ ok: true, data: { siteTitle: '小组共享网盘', stats: { fileCount: memFiles.size } } })));
        }
        if (action === 'write_text') {
          memFiles.set(params.path, Buffer.from(params.content, 'utf8'));
          return sendEnc(Buffer.from(JSON.stringify({ ok: true, data: { entry: { path: params.path }, renamed: false } })));
        }
        if (action === 'read_text') {
          const buf = memFiles.get(params.path);
          return sendEnc(Buffer.from(JSON.stringify({ ok: true, data: { path: params.path, content: buf.toString('utf8'), truncated: false } })));
        }
        if (action === 'delete') {
          const buf = memFiles.get(params.path);
          memFiles.delete(params.path);
          memTrash.set('trash_1', { id: 'trash_1', originalPath: params.path, data: buf });
          return sendEnc(Buffer.from(JSON.stringify({ ok: true, data: { deleted: true, permanent: false } })));
        }
        if (action === 'trash_list') {
          const items = [...memTrash.values()].map(({ id, originalPath }) => ({ id, originalPath }));
          return sendEnc(Buffer.from(JSON.stringify({ ok: true, data: { items } })));
        }
        if (action === 'trash_restore') {
          const it = memTrash.get(params.id);
          memFiles.set(it.originalPath, it.data);
          memTrash.delete(params.id);
          return sendEnc(Buffer.from(JSON.stringify({ ok: true, data: { entry: { path: it.originalPath } } })));
        }
        return sendEnc(Buffer.from(JSON.stringify({ ok: false, error: `unexpected action ${action}` })));
      }

      if (sub === '/file/upload') {
        const metaLen = plain.readUInt32BE(0);
        const meta = JSON.parse(plain.subarray(4, 4 + metaLen).toString('utf8'));
        const fileData = plain.subarray(4 + metaLen);
        memFiles.set(meta.path, Buffer.from(fileData));
        return sendEnc(Buffer.from(JSON.stringify({ ok: true, data: { entry: { path: meta.path, size: fileData.length }, renamed: false } })));
      }

      if (sub === '/file/download') {
        const { path: targetPath } = JSON.parse(plain.toString('utf8'));
        const fileData = memFiles.get(targetPath);
        const metaBuf = Buffer.from(JSON.stringify({ ok: true, path: targetPath, size: fileData.length, mime: 'application/octet-stream' }));
        const lenBuf = Buffer.alloc(4);
        lenBuf.writeUInt32BE(metaBuf.length, 0);
        return sendEnc(Buffer.concat([lenBuf, metaBuf, fileData]));
      }
    });
  });

  await new Promise((resolve) => mockServer.listen(0, '127.0.0.1', resolve));
  const { port } = mockServer.address();

  const client = new DriveAdminClient({
    baseUrl: `http://127.0.0.1:${port}`,
    adminPath: TEST_ADMIN_PATH,
    adminSecret: TEST_SECRET,
  });

  try {
    // 1. MCP initialize & tools/list
    const initResp = await handleJsonRpcMessage({ jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2024-11-05' } }, client);
    assert.equal(initResp.result.serverInfo.name, 'zdrive-mcp');

    const listResp = await handleJsonRpcMessage({ jsonrpc: '2.0', id: 2, method: 'tools/list' }, client);
    assert.equal(listResp.result.tools.length, 17);

    // 2. Write & read text via MCP tools
    const writeResp = await handleJsonRpcMessage({
      jsonrpc: '2.0',
      id: 3,
      method: 'tools/call',
      params: { name: 'drive_write_text', arguments: { path: 'meeting/note.md', content: '周会纪要 2026', overwrite: true } },
    }, client);
    assert.equal(writeResp.result.isError, false);

    const readResp = await handleJsonRpcMessage({
      jsonrpc: '2.0',
      id: 4,
      method: 'tools/call',
      params: { name: 'drive_read_text', arguments: { path: 'meeting/note.md' } },
    }, client);
    const readData = JSON.parse(readResp.result.content[0].text);
    assert.equal(readData.content, '周会纪要 2026');

    // 3. Soft delete -> trash list -> restore
    await handleJsonRpcMessage({ jsonrpc: '2.0', id: 5, method: 'tools/call', params: { name: 'drive_delete', arguments: { path: 'meeting/note.md' } } }, client);
    const trashResp = await handleJsonRpcMessage({ jsonrpc: '2.0', id: 6, method: 'tools/call', params: { name: 'drive_trash_list', arguments: {} } }, client);
    const trashData = JSON.parse(trashResp.result.content[0].text);
    assert.equal(trashData.items.length, 1);

    await handleJsonRpcMessage({ jsonrpc: '2.0', id: 7, method: 'tools/call', params: { name: 'drive_trash_restore', arguments: { id: 'trash_1' } } }, client);

    // 4. Encrypted binary upload & download via MCP tools
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'zdrive-mcp-test-'));
    const srcFile = path.join(tmpDir, 'sample.bin');
    const dstFile = path.join(tmpDir, 'downloaded.bin');
    const binaryPayload = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x00, 0xff, 0x10, 0x20]);
    fs.writeFileSync(srcFile, binaryPayload);

    const upResp = await handleJsonRpcMessage({
      jsonrpc: '2.0',
      id: 8,
      method: 'tools/call',
      params: { name: 'drive_upload_file', arguments: { localPath: srcFile, remotePath: 'assets/sample.bin', overwrite: true } },
    }, client);
    assert.equal(upResp.result.isError, false);

    const dlResp = await handleJsonRpcMessage({
      jsonrpc: '2.0',
      id: 9,
      method: 'tools/call',
      params: { name: 'drive_download_file', arguments: { remotePath: 'assets/sample.bin', localPath: dstFile } },
    }, client);
    assert.equal(dlResp.result.isError, false);
    assert.deepEqual(fs.readFileSync(dstFile), binaryPayload);

    fs.rmSync(tmpDir, { recursive: true, force: true });
  } finally {
    mockServer.close();
  }
});
