import fs from 'node:fs';
import path from 'node:path';
import { CryptoChannel, HEADER_ENC, ENC_SCHEME } from './crypto.mjs';

function normalizeAdminPath(raw) {
  let s = String(raw || '').trim();
  if (!s) throw new Error('ZDRIVE_ADMIN_PATH is required');
  if (!s.startsWith('/')) s = '/' + s;
  return s.replace(/\/+$/, '');
}

export class DriveAdminClient {
  constructor({ baseUrl, adminPath, adminSecret }) {
    if (!baseUrl) throw new Error('ZDRIVE_URL is required (e.g. https://drive.example.com)');
    this.baseUrl = String(baseUrl).trim().replace(/\/+$/, '');
    this.adminPath = normalizeAdminPath(adminPath);
    this.crypto = new CryptoChannel(adminSecret);
  }

  async _postEncrypted(subPath, plaintextBuf) {
    const urlPath = `${this.adminPath}${subPath}`;
    const fullUrl = `${this.baseUrl}${urlPath}`;
    const { body, headers, respAAD } = this.crypto.sealRequest('POST', urlPath, plaintextBuf);

    const resp = await fetch(fullUrl, {
      method: 'POST',
      headers,
      body,
    });

    if (!resp.ok) {
      throw new Error(`Encrypted channel rejected request (HTTP ${resp.status}). Check URL, ADMIN_PATH, ADMIN_SECRET, and clock sync.`);
    }
    if (resp.headers.get(HEADER_ENC.toLowerCase()) !== ENC_SCHEME) {
      throw new Error('Unexpected response header: missing encrypted channel marker');
    }

    const rawResp = Buffer.from(await resp.arrayBuffer());
    return this.crypto.decrypt(rawResp, respAAD);
  }

  async rpc(action, params = {}) {
    const payload = Buffer.from(JSON.stringify({ action, params }), 'utf8');
    const plain = await this._postEncrypted('/rpc', payload);
    const res = JSON.parse(plain.toString('utf8'));
    if (!res.ok) {
      throw new Error(res.error || `RPC action "${action}" failed`);
    }
    return res.data;
  }

  async uploadLocalFile(localFilePath, remotePath, overwrite = false) {
    const absLocal = path.resolve(localFilePath);
    const stat = fs.statSync(absLocal);
    if (!stat.isFile()) {
      throw new Error(`Not a regular file: ${absLocal}`);
    }
    if (stat.size > 100 * 1024 * 1024) {
      throw new Error('Local file exceeds 100MB encrypted MCP upload limit');
    }
    const fileBuf = fs.readFileSync(absLocal);
    const metaBuf = Buffer.from(JSON.stringify({ path: remotePath, overwrite: Boolean(overwrite) }), 'utf8');
    const headerLen = Buffer.alloc(4);
    headerLen.writeUInt32BE(metaBuf.length, 0);
    const frame = Buffer.concat([headerLen, metaBuf, fileBuf]);

    const plain = await this._postEncrypted('/file/upload', frame);
    const res = JSON.parse(plain.toString('utf8'));
    if (!res.ok) {
      throw new Error(res.error || 'Encrypted file upload failed');
    }
    return res.data;
  }

  async downloadToLocal(remotePath, localFilePath) {
    const payload = Buffer.from(JSON.stringify({ path: remotePath }), 'utf8');
    const plain = await this._postEncrypted('/file/download', payload);

    // If server returned an encrypted JSON error (starts with '{'), parse it
    if (plain.length > 0 && plain[0] === 0x7b) {
      const maybeErr = JSON.parse(plain.toString('utf8'));
      if (maybeErr && maybeErr.ok === false) {
        throw new Error(maybeErr.error || 'Encrypted file download failed');
      }
    }

    if (plain.length < 4) {
      throw new Error('Malformed encrypted download frame');
    }
    const metaLen = plain.readUInt32BE(0);
    if (metaLen === 0 || 4 + metaLen > plain.length) {
      throw new Error('Malformed encrypted download header');
    }
    const meta = JSON.parse(plain.subarray(4, 4 + metaLen).toString('utf8'));
    const fileBytes = plain.subarray(4 + metaLen);

    const absLocal = path.resolve(localFilePath);
    fs.mkdirSync(path.dirname(absLocal), { recursive: true });
    fs.writeFileSync(absLocal, fileBytes);
    return {
      savedTo: absLocal,
      remotePath: meta.path,
      size: fileBytes.length,
      mime: meta.mime,
    };
  }
}
