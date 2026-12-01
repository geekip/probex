import type { IncomingMessage } from 'node:http';
import catalog from '../../internal/webtext/messages.json';

const { codes, messages, english } = catalog as {
  codes: Record<string, string>;
  messages: Record<string, string>;
  english: Record<string, string>;
};

export function chinese(req: IncomingMessage, url: URL) {
  const choice = url.searchParams.get('lang');
  if (choice === 'zh' || choice === 'en') return choice === 'zh';
  return /^zh(?:[-,;]|$)/i.test(req.headers['accept-language'] || '');
}

export function message(zh: boolean, text: string, code = '') {
  if (!text) return text;
  return zh ? (messages[text] ?? codes[code] ?? text) : (english[code] ?? text);
}
