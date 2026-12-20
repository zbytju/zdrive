import crypto from 'node:crypto';

export const HEADER_TS = 'X-ZDrive-TS';
export const HEADER_NONCE = 'X-ZDrive-Nonce';
export const HEADER_SIG = 'X-ZDrive-Sig';
export const HEADER_ENC = 'X-ZDrive-Enc';
export const ENC_SCHEME = 'aes-256-gcm-v1';

const GCM_NONCE_SIZE = 12;
const GCM_TAG_SIZE = 16;

export class CryptoChannel {
  constructor(secretHex) {
    if (typeof secretHex !== 'string' || !/^[0-9a-fA-F]{64}$/.test(secretHex.trim())) {
      throw new Error('ZDRIVE_ADMIN_SECRET must be a 64-character hex string (32 bytes)');
    }
    const masterKey = Buffer.from(secretHex.trim(), 'hex');
    this.authKey = deriveSubkey(masterKey, 'zdrive-auth-v1');
    this.encKey = deriveSubkey(masterKey, 'zdrive-enc-v1');
  }

  buildAAD(kind, method, urlPath, ts, nonce) {
    return Buffer.from(`${kind}\n${method}\n${urlPath}\n${ts}\n${nonce}`, 'utf8');
  }

  signRequest(method, urlPath, ts, nonce, rawBody) {
    const bodyHex = crypto.createHash('sha256').update(rawBody).digest('hex');
    const msg = `${method}\n${urlPath}\n${ts}\n${nonce}\n${bodyHex}`;
    return crypto.createHmac('sha256', this.authKey).update(msg, 'utf8').digest('hex');
  }

  verifyRequest(method, urlPath, ts, nonce, sigHex, rawBody) {
    if (!sigHex || sigHex.length !== 64) return false;
    const expected = Buffer.from(this.signRequest(method, urlPath, ts, nonce, rawBody), 'hex');
    const provided = Buffer.from(sigHex, 'hex');
    if (expected.length !== provided.length) return false;
    return crypto.timingSafeEqual(expected, provided);
  }

  encrypt(plaintext, aad) {
    const plainBuf = Buffer.isBuffer(plaintext) ? plaintext : Buffer.from(plaintext);
    const iv = crypto.randomBytes(GCM_NONCE_SIZE);
    const cipher = crypto.createCipheriv('aes-256-gcm', this.encKey, iv);
    cipher.setAAD(aad);
    const ct = Buffer.concat([cipher.update(plainBuf), cipher.final()]);
    const tag = cipher.getAuthTag();
    return Buffer.concat([iv, ct, tag]);
  }

  decrypt(envelope, aad) {
    const buf = Buffer.isBuffer(envelope) ? envelope : Buffer.from(envelope);
    if (buf.length < GCM_NONCE_SIZE + GCM_TAG_SIZE) {
      throw new Error('Encrypted payload too short');
    }
    const iv = buf.subarray(0, GCM_NONCE_SIZE);
    const tag = buf.subarray(buf.length - GCM_TAG_SIZE);
    const ct = buf.subarray(GCM_NONCE_SIZE, buf.length - GCM_TAG_SIZE);
    const decipher = crypto.createDecipheriv('aes-256-gcm', this.encKey, iv);
    decipher.setAAD(aad);
    decipher.setAuthTag(tag);
    return Buffer.concat([decipher.update(ct), decipher.final()]);
  }

  sealRequest(method, urlPath, plaintext) {
    const ts = String(Math.floor(Date.now() / 1000));
    const nonce = crypto.randomBytes(16).toString('hex');
    const reqAAD = this.buildAAD('REQ', method, urlPath, ts, nonce);
    const respAAD = this.buildAAD('RESP', method, urlPath, ts, nonce);
    const encryptedBody = this.encrypt(plaintext, reqAAD);
    const sig = this.signRequest(method, urlPath, ts, nonce, encryptedBody);
    return {
      body: encryptedBody,
      headers: {
        'Content-Type': 'application/octet-stream',
        [HEADER_TS]: ts,
        [HEADER_NONCE]: nonce,
        [HEADER_SIG]: sig,
      },
      respAAD,
    };
  }
}

function deriveSubkey(masterKey, label) {
  return crypto.createHmac('sha256', masterKey).update(label, 'utf8').digest();
}
