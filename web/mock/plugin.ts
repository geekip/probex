import { randomBytes } from 'node:crypto';
import { allows } from '../src/features/nodes/types';
import shortcutDefaults from '../assets/shortcut-defaults.json';
import { existsSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import type { IncomingMessage, ServerResponse } from 'node:http';
import type { Duplex } from 'node:stream';
import { TLSSocket } from 'node:tls';
import { setTimeout as delay } from 'node:timers/promises';
import type { Plugin } from 'vite';
import { WebSocketServer, type WebSocket } from 'ws';
import { fixtures, commandResult, encode, type MockCommand } from './data';
import { fileSocket } from './file-socket';
import { mockStreams, type MockStreamSocket } from './streams';
import { chinese, message } from './language';
import { terminal } from './terminal';
import { mockBinding, validMockCode } from './security';
import { workspace, mockError } from './workspace';
import {
  globalDefaults,
  type GlobalSettings,
  type SettingsPatch,
} from '../src/app/settings/model';

const settingsFields = {
  ...globalDefaults,
  browser: { ...globalDefaults.browser, shortcuts: shortcutDefaults },
};

function checkFields(input: unknown, schema: Record<string, unknown>) {
  if (!input || typeof input !== 'object' || Array.isArray(input))
    throw mockError(400, 'expected a settings object', 'invalid_params');
  for (const [key, value] of Object.entries(input)) {
    if (!Object.hasOwn(schema, key))
      throw mockError(400, `unknown field "${key}"`, 'invalid_params');
    const group = schema[key];
    if (group && typeof group === 'object' && !Array.isArray(group))
      checkFields(value, group as Record<string, unknown>);
  }
}

function mergeSettings(
  base: GlobalSettings,
  patch: SettingsPatch = {},
): GlobalSettings {
  return {
    browser: {
      title:
        (patch.browser?.title ?? base.browser.title).trim() ||
        globalDefaults.browser.title,
      editor: { ...base.browser.editor, ...patch.browser?.editor },
      terminal: { ...base.browser.terminal, ...patch.browser?.terminal },
      files: { ...base.browser.files, ...patch.browser?.files },
      transfers: { ...base.browser.transfers, ...patch.browser?.transfers },
      shortcuts: Object.fromEntries(
        Object.entries(
          patch.browser?.shortcuts ?? base.browser.shortcuts,
        ).filter(
          ([id, value]) =>
            value !== shortcutDefaults[id as keyof typeof shortcutDefaults] &&
            !value.includes(' '),
        ),
      ),
    },
    agent: { ...base.agent, ...patch.agent },
    server: { ...base.server, ...patch.server },
  };
}

function settingsDelta(
  current: Record<string, unknown>,
  defaults: Record<string, unknown>,
) {
  const changes: Record<string, unknown> = {};
  for (const [name, value] of Object.entries(current)) {
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      const nested = settingsDelta(
        value as Record<string, unknown>,
        (defaults[name] ?? {}) as Record<string, unknown>,
      );
      if (Object.keys(nested).length) changes[name] = nested;
    } else if (JSON.stringify(value) !== JSON.stringify(defaults[name]))
      changes[name] = value;
  }
  return changes;
}

export function mockPlugin(): Plugin {
  let data = fixtures();
  const configPath = process.env.PROBEX_MOCK_CONFIG;
  const stored: {
    password?: string;
    two_factor?: boolean;
    settings?: SettingsPatch;
  } =
    configPath && existsSync(configPath)
      ? JSON.parse(readFileSync(configPath, 'utf8').trim() || '{}')
      : {};
  checkFields(stored, {
    password: '',
    two_factor: false,
    settings: settingsFields,
  });
  let config = {
    password: stored.password || 'mock',
    two_factor: stored.two_factor ?? false,
    settings: mergeSettings(globalDefaults, stored.settings),
  };
  function saveConfig(next: typeof config) {
    if (configPath) {
      const temp = configPath + '.' + randomBytes(8).toString('hex');
      const overrides = settingsDelta(next.settings, globalDefaults);
      const stored = {
        password: next.password,
        two_factor: next.two_factor || undefined,
        settings: Object.keys(overrides).length ? overrides : undefined,
      };
      writeFileSync(temp, JSON.stringify(stored, null, 2) + '\n', {
        mode: 0o600,
      });
      renameSync(temp, configPath);
    }
    config = next;
  }
  if (configPath && !existsSync(configPath)) saveConfig(config);
  let nextNodeID = data.nodes.length + 1;
  let busy = new Map(
    data.commands
      .filter((c) => c.status === 'running' || c.status === 'queued')
      .map((c) => [c.node_id, c.id]),
  );
  let terminalSlots = new Map<string, number>();
  const files = workspace(() => data.nodes);
  const sessions = new Map<string, ReturnType<typeof setTimeout>>();
  const challenges = new Map<string, { expires: number; attempts: number }>();
  function loginChallenge() {
    const now = Date.now();
    for (const [id, challenge] of challenges)
      if (challenge.expires <= now) challenges.delete(id);
    const id = randomBytes(24).toString('hex');
    challenges.set(id, { expires: now + 120_000, attempts: 0 });
    return id;
  }
  const localNameTaken = (name: string, id?: string) =>
    (id !== '0' && name === 'Probexd-Local') ||
    data.nodes.some(
      (n) => n.id !== id && n.name === name && (id === '0' || n.id === '0'),
    );
  const nameTaken = (name: string, exceptID?: string) =>
    data.nodes.some(
      (n) =>
        n.name === name &&
        n.id !== exceptID &&
        ['invited', 'review', 'approved'].includes(n.admission),
    );
  const timers = new Set<ReturnType<typeof setTimeout>>();
  const sockets = new WebSocketServer({ noServer: true });
  const owners = new Map<
    WebSocket,
    { nodeID: string; session?: string; owner?: string }
  >();
  const workspaceSockets = new Map<WebSocket, ReturnType<typeof mockStreams>>();
  function openTerminal(
    socket: MockStreamSocket,
    node: (typeof data.nodes)[number],
    cwd: string,
  ) {
    const slots = terminalSlots;
    slots.set(node.id, (slots.get(node.id) || 0) + 1);
    terminal(
      socket,
      node,
      () => {
        const count = (slots.get(node.id) || 1) - 1;
        if (count) slots.set(node.id, count);
        else slots.delete(node.id);
      },
      cwd,
    );
  }
  const sessionOf = (req: IncomingMessage) =>
    req.headers.cookie
      ?.split('; ')
      .find((c) => c.startsWith('probex_mock_session='))
      ?.split('=')[1];
  function originOf(req: IncomingMessage) {
    return (
      (req.socket instanceof TLSSocket && req.socket.encrypted
        ? 'https://'
        : 'http://') + req.headers.host
    );
  }
  function revoke(session?: string) {
    if (!session) return;
    clearTimeout(sessions.get(session));
    sessions.delete(session);
    for (const [socket, page] of owners)
      if (page.session === session) socket.close(1000, 'session ended');
  }
  function authenticated(req: IncomingMessage) {
    const cookie = sessionOf(req);
    return !!cookie && sessions.has(cookie);
  }
  function reset() {
    for (const timer of timers) clearTimeout(timer);
    timers.clear();
    for (const socket of sockets.clients) socket.close(1000, 'mock data reset');
    terminalSlots = new Map<string, number>();
    files.reset();
    data = fixtures();
    nextNodeID = data.nodes.length + 1;
    busy = new Map(
      data.commands
        .filter((c) => c.status === 'running' || c.status === 'queued')
        .map((c) => [c.node_id, c.id]),
    );
  }
  function later(action: () => void, delay: number) {
    const timer = setTimeout(() => {
      timers.delete(timer);
      action();
    }, delay);
    timers.add(timer);
  }
  const json = (res: ServerResponse, status: number, value: unknown) => {
    res.writeHead(status, {
      'Content-Type': 'application/json; charset=utf-8',
      'Cache-Control': 'no-store',
    });
    res.end(JSON.stringify(value));
  };
  return {
    name: 'probex-mock',
    apply: 'serve',
    transformIndexHtml(html) {
      const title = config.settings.browser.title
        .replaceAll('&', '&amp;')
        .replaceAll('<', '&lt;')
        .replaceAll('>', '&gt;');
      return {
        html: html.replace(
          '<title>Probex</title>',
          () => `<title>${title}</title>`,
        ),
        tags: [
          {
            tag: 'script',
            attrs: { type: 'module', src: '/mock/controls.ts' },
            injectTo: 'head',
          },
        ],
      };
    },
    configureServer(server) {
      function manage(
        method: string,
        nodeID: string,
        target: string,
        body: Record<string, unknown>,
        owner: string,
      ) {
        if (method === 'security.get')
          return {
            twoFactor: config.two_factor,
            protected: true,
            passwordManaged: true,
          };
        if (method === 'security.2fa.setup') return mockBinding;
        if (
          method === 'security.password.update' ||
          method === 'security.2fa.enable' ||
          method === 'security.2fa.disable'
        ) {
          if (body.currentPassword !== config.password)
            throw mockError(
              400,
              'incorrect current password',
              'invalid_current_password',
            );
        }
        if (method === 'security.password.update') {
          if (typeof body.newPassword !== 'string' || !body.newPassword.trim())
            throw mockError(
              400,
              'new password required',
              'new_password_required',
            );
          saveConfig({ ...config, password: body.newPassword });
          challenges.clear();
          return { ok: true };
        }
        if (
          method === 'security.2fa.enable' ||
          method === 'security.2fa.disable'
        ) {
          if (!validMockCode(body.code))
            throw mockError(
              400,
              'incorrect verification code',
              'invalid_2fa_code',
            );
          saveConfig({
            ...config,
            two_factor: method === 'security.2fa.enable',
          });
          challenges.clear();
          return { twoFactor: config.two_factor };
        }
        if (method === 'settings.get') return config.settings;
        if (method === 'settings.update' || method === 'settings.reset') {
          if (method === 'settings.update') checkFields(body, settingsFields);
          saveConfig({
            ...config,
            settings:
              method === 'settings.reset'
                ? structuredClone(globalDefaults)
                : mergeSettings(config.settings, body as SettingsPatch),
          });
          files.publish({ topic: 'settings' });
          return config.settings;
        }
        if (method.startsWith('forwards.'))
          return files.forwardCall(method, nodeID, target, body);
        if (method.startsWith('downloads.'))
          return files.downloadCall(method, nodeID, target, body, owner);
        for (const node of data.nodes) {
          if (
            node.admission === 'invited' &&
            node.key_expires_at &&
            Date.parse(node.key_expires_at) <= Date.now()
          ) {
            node.admission = 'expired';
            node.status = 'expired';
            files.publish({ topic: 'nodes' }, node.id);
          }
        }
        if (method === 'nodes.list') {
          for (const node of data.nodes)
            if (node.online) node.last_seen = new Date().toISOString();
          return data.nodes;
        }

        if (method === 'commands.get' || method === 'commands.summary') {
          const command = data.commands.find((c) => c.id === target);
          if (!command) throw mockError(404, 'not found', 'not_found');
          if (method === 'commands.get') return command;
          if (command.node_id !== nodeID)
            throw mockError(404, 'not found', 'not_found');
          return { ...command, stdout: null, stderr: null };
        }
        let node = data.nodes.find((n) => n.id === nodeID);
        const create = method === 'nodes.add';
        if (create || method === 'nodes.enroll') {
          if (create) {
            if (
              typeof body.name !== 'string' ||
              !/^[\p{L}\p{N}_.-]{1,64}$/u.test(body.name)
            ) {
              throw mockError(400, 'invalid node name', 'invalid_name');
            }
            if (localNameTaken(body.name) || nameTaken(body.name)) {
              throw mockError(409, 'node name already exists', 'name_exists');
            }
            node = {
              id: String(nextNodeID++),
              name: body.name,
              online: false,
              admission: 'invited',
              join_mode: 'key',
              status: 'pending',
              created_at: new Date().toISOString(),
              info: {
                hostname: '',
                os: '',
                platform: '',
                kernel: '',
                arch: '',
                cpus: 0,
                cpu_model: '',
                uptime_seconds: 0,
              },
              last_seen: '0001-01-01T00:00:00Z',
            };
            data.nodes.unshift(node);
          }
          if (!node) {
            throw mockError(404, 'not found', 'not_found');
          }
          if (
            node.join_mode !== 'key' ||
            !['invited', 'expired'].includes(node.admission)
          ) {
            throw mockError(
              409,
              'node admission state does not allow this operation',
            );
          }
          if (nameTaken(node.name, node.id)) {
            throw mockError(409, 'node name already exists', 'name_exists');
          }
          node.admission = 'invited';
          node.status = 'pending';
          const expires_at = new Date(Date.now() + 86400_000).toISOString();
          node.key_expires_at = expires_at;
          const token = randomBytes(32).toString('hex');
          files.publish({ topic: 'nodes' }, node.id);
          return { node, token, expires_at };
        }
        if (!node) {
          throw mockError(404, 'not found', 'not_found');
        }
        if (method === 'nodes.approve' || method === 'nodes.reject') {
          if (node.join_mode !== 'request' || node.admission !== 'review') {
            throw mockError(
              409,
              'node admission state does not allow this operation',
            );
          }
          node.admission = method === 'nodes.approve' ? 'approved' : 'rejected';
          node.status = method === 'nodes.approve' ? 'offline' : 'rejected';
          node.online = false;
          if (method === 'nodes.approve')
            node.joined_at = new Date().toISOString();
          files.publish({ topic: 'nodes' }, node.id);
          return node;
        }
        if (method === 'nodes.get') {
          return node;
        }
        if (method === 'nodes.rename') {
          if (
            typeof body.name !== 'string' ||
            !/^[\p{L}\p{N}_.-]{1,64}$/u.test(body.name) ||
            Buffer.byteLength(body.name) > 64
          ) {
            throw mockError(400, 'invalid node name', 'invalid_name');
          }
          if (
            node.name !== body.name &&
            (localNameTaken(body.name, node.id) ||
              (['invited', 'review', 'approved'].includes(node.admission) &&
                nameTaken(body.name, node.id)))
          ) {
            throw mockError(409, 'node name already exists', 'name_exists');
          }
          node.name = body.name;
          data.nodes.sort((a, b) => a.name.localeCompare(b.name));
          files.publish({ topic: 'nodes' }, node.id);
          return node;
        }
        if (method === 'nodes.remove') {
          for (const workspace of workspaceSockets.values())
            workspace.closeNode(node.id);
          for (const [socket, owner] of owners)
            if (owner.nodeID === node.id)
              socket.close(1000, 'mock node removed');
          files.removeNode(node.id);
          data.nodes = data.nodes.filter((n) => n.id !== node!.id);
          data.commands = data.commands.filter((c) => c.node_id !== node!.id);
          busy.delete(node.id);
          files.publish({ topic: 'nodes' }, node.id);
          return { ok: true };
        }
        if (method === 'commands.history') {
          const offset = Number(body.offset || 0);
          return data.commands
            .filter((c) => c.node_id === node!.id)
            .slice(offset, offset + 20)
            .map((c) => ({ ...c, stdout: null, stderr: null }));
        }
        if (method === 'commands.clear') {
          data.commands = data.commands.filter(
            (c) =>
              c.node_id !== node!.id ||
              c.status === 'queued' ||
              c.status === 'running',
          );
          files.publish({ topic: 'commands', node_id: node.id });
          return data.commands
            .filter((c) => c.node_id === node!.id)
            .slice(0, 20)
            .map((c) => ({ ...c, stdout: null, stderr: null }));
        }
        if (method === 'commands.start') {
          if (!allows(node, 'command'))
            throw mockError(403, 'command disabled by Agent configuration');
          if (!node.online || busy.has(node.id)) {
            throw mockError(409, 'node offline or busy', 'node_busy');
          }
          if (typeof body.command !== 'string' || !body.command.trim()) {
            throw mockError(400, 'command required');
          }
          const record: MockCommand = {
            id: randomBytes(16).toString('hex'),
            node_id: node.id,
            command: body.command,
            timeout_seconds: Number(body.timeout_seconds) || 60,
            status: 'queued',
            created_at: new Date().toISOString(),
            stdout: '',
            stderr: '',
          };
          data.commands.unshift(record);
          busy.set(node.id, record.id);
          const commandScope = {
            topic: 'commands' as const,
            node_id: node.id,
          };
          files.publish(commandScope, record.id);
          later(() => {
            if (!data.nodes.some((n) => n.id === record.node_id)) return;
            record.status = 'running';
            record.stdout = encode('Mock task started…\n');
            files.publish(commandScope, record.id);
          }, 650);
          later(
            () => {
              if (!data.nodes.some((n) => n.id === record.node_id)) return;
              Object.assign(record, commandResult(record.command, node!), {
                finished_at: new Date().toISOString(),
              });
              busy.delete(record.node_id);
              files.publish(commandScope, record.id);
            },
            record.command === 'mock:slow' ? 12000 : 1800,
          );
          return record;
        }
        throw mockError(404, 'not found', 'not_found');
      }
      const upgrade = (req: IncomingMessage, socket: Duplex, head: Buffer) => {
        const url = new URL(req.url!, 'http://mock.local');
        if (!url.pathname.startsWith('/ws/')) return;
        const reject = (status: number) =>
          socket.end(
            `HTTP/1.1 ${status} Rejected\r\nConnection: close\r\n\r\n`,
          );
        const session = sessionOf(req) || '';
        if (req.headers.origin !== originOf(req)) {
          reject(403);
          return;
        }
        if (url.pathname === '/ws/manage') {
          sockets.handleUpgrade(req, socket, head, (ws) => {
            if (!authenticated(req)) {
              ws.send(JSON.stringify({ type: 'unauthenticated' }));
              ws.close(1008, 'login required');
              return;
            }
            owners.set(ws, { nodeID: '', session });
            ws.once('close', () => owners.delete(ws));
            const owner = files.open(ws, session, chinese(req, url));
            workspaceSockets.set(
              ws,
              mockStreams(
                ws,
                () => files.chinese(owner),
                (stream, type, setup) => {
                  if (type === 'file.open' && setup.request) {
                    fileSocket(stream, files, owner, {
                      node: setup.node,
                      request: setup.request,
                    });
                    return;
                  }
                  const node = data.nodes.find((n) => n.id === setup.node);
                  if (
                    type !== 'terminal.open' ||
                    !node?.online ||
                    !allows(node, 'terminal') ||
                    (terminalSlots.get(node.id) || 0) >= 8
                  ) {
                    stream.send(
                      JSON.stringify({
                        type: 'term_exit',
                        error: message(
                          files.chinese(owner),
                          'node offline or terminal limit reached',
                          'terminal_unavailable',
                        ),
                      }),
                    );
                    stream.close();
                    return;
                  }
                  stream.send(JSON.stringify({ type: 'term_ready' }));
                  openTerminal(stream, node, setup.cwd || '');
                },
              ),
            );
            ws.once('close', () => {
              workspaceSockets.delete(ws);
              for (const [client, page] of owners)
                if (page.owner === owner)
                  client.close(1000, 'page disconnected');
            });
            ws.on('message', async (raw, binary) => {
              if (binary) return;
              let request;
              try {
                request = JSON.parse(raw.toString());
                if (request.type !== 'request') return;
                if (req.headers.cookie?.includes('probex_mock_weak_network=1'))
                  await delay(1200);
                if (ws.readyState !== 1) return;
                const result = manage(
                  request.method,
                  request.node || '',
                  request.target || '',
                  request.params || {},
                  owner,
                );
                ws.send(
                  JSON.stringify({ type: 'response', id: request.id, result }),
                );
              } catch (e) {
                const failure = e as Error & { status?: number; code?: string };
                ws.send(
                  JSON.stringify({
                    type: 'response',
                    id: request?.id,
                    error: {
                      status: failure.status || 400,
                      code: failure.code || 'invalid_request',
                      message: message(
                        files.chinese(owner),
                        failure.message,
                        failure.code || 'invalid_request',
                      ),
                    },
                  }),
                );
              }
            });
          });
          return;
        }
        if (!authenticated(req)) {
          reject(401);
          return;
        }
        if (url.pathname === '/ws/files') {
          const owner = url.searchParams.get('file_session') || '';
          if (!files.owns(owner, session)) {
            reject(403);
            return;
          }
          sockets.handleUpgrade(req, socket, head, (ws) => {
            owners.set(ws, { nodeID: '', session, owner });
            ws.once('close', () => owners.delete(ws));
            fileSocket(ws, files, owner);
          });
          return;
        }
        const match = url.pathname.match(/^\/ws\/terminal\/([^/]+)$/);
        if (!match) {
          reject(404);
          return;
        }
        const node = data.nodes.find((n) => n.id === match[1]);
        const status = !authenticated(req)
          ? 401
          : !node?.online ||
              !allows(node, 'terminal') ||
              (terminalSlots.get(node.id) || 0) >= 8
            ? 409
            : 101;
        if (status !== 101) {
          socket.end(
            `HTTP/1.1 ${status} Rejected\r\nConnection: close\r\n\r\n`,
          );
          return;
        }
        sockets.handleUpgrade(req, socket, head, (ws) => {
          owners.set(ws, { nodeID: node!.id, session: sessionOf(req) });
          ws.once('close', () => owners.delete(ws));
          openTerminal(ws, node!, url.searchParams.get('cwd') || '');
        });
      };
      server.httpServer!.on('upgrade', upgrade);
      server.httpServer!.once('close', () => {
        files.reset();
        for (const session of sessions.keys()) revoke(session);
        for (const timer of timers) clearTimeout(timer);
        for (const socket of sockets.clients) socket.terminate();
        sockets.close();
        server.httpServer!.off('upgrade', upgrade);
      });
      server.middlewares.use(async (req, res, next) => {
        const url = new URL(req.url!, 'http://mock.local');
        const zh = chinese(req, url);
        const problem = (
          status: number,
          error: string,
          code = 'invalid_request',
        ) => json(res, status, { error: message(zh, error, code), code });
        if (url.pathname === '/healthz') {
          json(res, 200, { status: 'ok' });
          return;
        }
        if (!url.pathname.startsWith('/api/')) {
          next();
          return;
        }
        const webRoute = [
          '/api/login',
          '/api/logout',
          '/api/mock/scenario',
        ].includes(url.pathname);
        const attachment =
          /^\/api\/(downloads\/[^/]+|nodes\/[^/]+\/preview)$/.test(
            url.pathname,
          );
        if (
          !(webRoute && req.method === 'POST') &&
          !(url.pathname === '/api/session' && req.method === 'GET') &&
          !(attachment && ['GET', 'HEAD'].includes(req.method!))
        ) {
          problem(404, 'not found', 'not_found');
          return;
        }
        if (req.headers.origin && req.headers.origin !== originOf(req)) {
          problem(403, 'origin rejected');
          return;
        }
        try {
          if (
            !url.pathname.startsWith('/api/mock/') &&
            req.headers.cookie
              ?.split('; ')
              .includes('probex_mock_weak_network=1')
          ) {
            await delay(1200);
            if (res.destroyed) return;
          }
          let body: Record<string, unknown> = {},
            raw = Buffer.alloc(0);
          if (['POST', 'PATCH', 'PUT'].includes(req.method!)) {
            const chunks = [];
            for await (const chunk of req) chunks.push(chunk);
            raw = Buffer.concat(chunks);
            if (
              raw.length &&
              req.headers['content-type']?.includes('application/json')
            )
              body = JSON.parse(raw.toString());
          }
          const path = url.pathname.slice(5),
            method = req.method;
          if (path === 'session') {
            json(res, 200, { authenticated: authenticated(req) });
            return;
          }
          if (path === 'login' && method === 'POST') {
            if (typeof body.challenge === 'string') {
              const challenge = challenges.get(body.challenge);
              if (!challenge || challenge.expires <= Date.now()) {
                challenges.delete(body.challenge);
                problem(
                  400,
                  'login challenge expired',
                  'login_challenge_expired',
                );
                return;
              }
              if (!validMockCode(body.code)) {
                if (++challenge.attempts === 5)
                  challenges.delete(body.challenge);
                problem(400, 'incorrect verification code', 'invalid_2fa_code');
                return;
              }
              challenges.delete(body.challenge);
            } else if (body.password !== config.password) {
              problem(401, 'invalid password');
              return;
            } else if (config.two_factor) {
              revoke(sessionOf(req));
              json(res, 200, { challenge: loginChallenge() });
              return;
            }
            revoke(sessionOf(req));
            const session = randomBytes(16).toString('hex');
            sessions.set(
              session,
              setTimeout(
                () => revoke(session),
                config.settings.server.session_hours * 3600_000,
              ),
            );
            res.setHeader(
              'Set-Cookie',
              `probex_mock_session=${session}; Path=/; HttpOnly; SameSite=Strict`,
            );
            json(res, 200, { authenticated: true });
            return;
          }
          if (!authenticated(req)) {
            problem(401, 'login required');
            return;
          }
          if (attachment && files.handle(req, res, url, sessionOf(req))) return;
          if (path === 'logout' && method === 'POST') {
            const session = sessionOf(req);
            revoke(session);
            res.setHeader(
              'Set-Cookie',
              'probex_mock_session=; Path=/; Max-Age=0',
            );
            json(res, 200, { ok: true });
            return;
          }
          if (path === 'mock/scenario' && method === 'POST') {
            if (body.scenario === 'default') reset();
            else if (body.scenario === 'empty') {
              reset();
              data.nodes = [];
              data.commands = [];
              busy.clear();
            } else if (
              body.scenario === 'offline' ||
              body.scenario === 'online' ||
              body.scenario === 'enroll'
            ) {
              for (const socket of sockets.clients)
                socket.close(1000, 'mock scenario changed');
              const info = { ...fixtures().nodes[0].info };
              for (const node of data.nodes) {
                if (body.scenario === 'enroll') {
                  if (node.admission !== 'invited') continue;
                  node.admission = 'approved';
                  node.joined_at = new Date().toISOString();
                  node.key_expires_at = undefined;
                  node.info = { ...info, hostname: node.name };
                } else if (node.admission !== 'approved') continue;
                node.online = body.scenario !== 'offline';
                node.status = node.online ? 'online' : 'offline';
                if (node.online) node.last_seen = new Date().toISOString();
                files.publish({ topic: 'nodes' }, node.id);
                files.publish({ topic: 'forwards', node_id: node.id });
              }
            } else {
              problem(400, 'unknown mock scenario');
              return;
            }
            if (body.scenario === 'offline') files.offline();
            json(res, 200, { ok: true });
            return;
          }
          problem(404, 'not found', 'not_found');
        } catch (error) {
          server.config.logger.error(`Mock API: ${String(error)}`);
          problem(500, 'mock request failed', 'internal');
        }
      });
      server.config.logger.info(
        'Probex Mock: 27 nodes; simulated API/terminals; node data resets on restart.',
      );
    },
  };
}
