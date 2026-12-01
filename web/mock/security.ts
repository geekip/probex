import { createHmac } from 'node:crypto';

// Public RFC 6238 test seed.
const key = 'GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ';
export const mockBinding = {
  key,
  uri:
    'otpauth://totp/Probex%20Mock:admin?secret=' +
    key +
    '&issuer=Probex%20Mock',
};

export function validMockCode(code: unknown) {
  if (code === '123456') return true;
  if (typeof code !== 'string' || !/^\d{6}$/.test(code)) return false;
  const step = Math.floor(Date.now() / 30_000);
  const counter = Buffer.alloc(8);
  return [-1, 0, 1].some((offset) => {
    counter.writeBigUInt64BE(BigInt(step + offset));
    const hash = createHmac('sha1', '12345678901234567890')
      .update(counter)
      .digest();
    const start = hash[hash.length - 1] & 15;
    const value = (hash.readUInt32BE(start) & 0x7fffffff) % 1_000_000;
    return String(value).padStart(6, '0') === code;
  });
}
