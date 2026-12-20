#!/usr/bin/env node
import fs from 'node:fs';
import readline from 'node:readline';
import { DriveAdminClient } from './client.mjs';

function loadEnvFileIfSet() {
  const envFile = process.env.ZDRIVE_ENV_FILE;
  if (!envFile || !fs.existsSync(envFile)) return;
  const content = fs.readFileSync(envFile, 'utf8');
  for (const rawLine of content.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    const eq = line.indexOf('=');
    if (eq <= 0) continue;
    const key = line.slice(0, eq).trim();
    let val = line.slice(eq + 1).trim();
    if ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'"))) {
      val = val.slice(1, -1);
    }
    if (!process.env[key]) {
      process.env[key] = val;
    }
  }
}

loadEnvFileIfSet();

const TOOLS = [
  {
    name: 'drive_status',
    description: '获取小组网盘的磁盘空间使用情况、总配额、文件/文件夹数量、回收站数量以及服务配置。',
    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
  },
  {
    name: 'drive_list',
    description: '列出指定目录下的文件和文件夹；开启 recursive 可获取完整目录树。',
    inputSchema: {
      type: 'object',
      properties: {
        path: { type: 'string', description: '目录相对路径，留空表示根目录' },
        recursive: { type: 'boolean', description: '是否递归列出子目录（默认 false）' },
        maxDepth: { type: 'integer', description: '递归最大深度（默认 8）' },
      },
      additionalProperties: false,
    },
  },
  {
    name: 'drive_search',
    description: '按关键词在网盘内搜索匹配的文件或文件夹。',
    inputSchema: {
      type: 'object',
      properties: {
        query: { type: 'string', description: '搜索关键词（不区分大小写）' },
        path: { type: 'string', description: '限定搜索起始目录，留空表示全盘' },
        limit: { type: 'integer', description: '最多返回条数（默认 200）' },
      },
      required: ['query'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_read_text',
    description: '读取网盘中文本、Markdown、JSON、CSV、代码等文件的内容。',
    inputSchema: {
      type: 'object',
      properties: {
        path: { type: 'string', description: '文件相对路径，例如 notes/todo.md' },
        maxBytes: { type: 'integer', description: '最大读取字节数（默认 524288，上限 4194304）' },
      },
      required: ['path'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_write_text',
    description: '在网盘中新建或写入文本/Markdown/代码文件（父目录不存在时会自动创建）。',
    inputSchema: {
      type: 'object',
      properties: {
        path: { type: 'string', description: '目标文件相对路径，例如 docs/summary.md' },
        content: { type: 'string', description: 'UTF-8 文本内容' },
        overwrite: { type: 'boolean', description: '同名时是否覆盖（默认 false，自动追加后缀）' },
      },
      required: ['path', 'content'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_upload_file',
    description: '将本机文件通过 AES-256-GCM 加密通道上传到网盘（上限 100MB）。',
    inputSchema: {
      type: 'object',
      properties: {
        localPath: { type: 'string', description: '本机文件绝对路径' },
        remotePath: { type: 'string', description: '网盘目标相对路径，例如 reports/final.pdf' },
        overwrite: { type: 'boolean', description: '同名时是否覆盖（默认 false）' },
      },
      required: ['localPath', 'remotePath'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_download_file',
    description: '通过 AES-256-GCM 加密通道将网盘文件下载到本机路径（上限 100MB）。',
    inputSchema: {
      type: 'object',
      properties: {
        remotePath: { type: 'string', description: '网盘文件相对路径' },
        localPath: { type: 'string', description: '保存到本机的绝对路径' },
      },
      required: ['remotePath', 'localPath'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_mkdir',
    description: '在网盘中创建目录（自动创建多级父目录）。',
    inputSchema: {
      type: 'object',
      properties: {
        path: { type: 'string', description: '目录相对路径，例如 2026项目/资料' },
      },
      required: ['path'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_move_or_rename',
    description: '单条或批量移动、重命名文件与文件夹，适合AI批量整理网盘目录。',
    inputSchema: {
      type: 'object',
      properties: {
        items: {
          type: 'array',
          description: '待处理项目列表',
          items: {
            type: 'object',
            properties: {
              from: { type: 'string', description: '原文件或文件夹相对路径' },
              toDir: { type: 'string', description: '目标文件夹路径（留空字符串 "" 表示根目录；省略此字段则原地重命名）' },
              newName: { type: 'string', description: '可选的新名称' },
            },
            required: ['from'],
            additionalProperties: false,
          },
        },
      },
      required: ['items'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_delete',
    description: '删除网盘中的文件或文件夹。默认移入隐藏回收站；仅在 permanent=true 时彻底删除。',
    inputSchema: {
      type: 'object',
      properties: {
        path: { type: 'string', description: '文件或文件夹相对路径' },
        permanent: { type: 'boolean', description: '是否跳过回收站彻底删除（默认 false）' },
      },
      required: ['path'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_trash_list',
    description: '查看隐藏回收站中的所有已删除项目（含 trashId、原路径、大小与删除时间）。',
    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
  },
  {
    name: 'drive_trash_restore',
    description: '将回收站中的文件或文件夹恢复到原路径（或指定目标目录）。',
    inputSchema: {
      type: 'object',
      properties: {
        id: { type: 'string', description: '回收站项目的 ID（由 drive_trash_list 获取）' },
        targetDir: { type: 'string', description: '可选：恢复到的目标目录，留空则恢复到原目录' },
      },
      required: ['id'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_trash_purge',
    description: '彻底清理回收站中的指定项目，或一次性清空整个回收站释放空间。',
    inputSchema: {
      type: 'object',
      properties: {
        id: { type: 'string', description: '要彻底删除的回收站项目 ID（当 all=true 时可省略）' },
        all: { type: 'boolean', description: '是否清空整个回收站（默认 false）' },
      },
      additionalProperties: false,
    },
  },
  {
    name: 'drive_share_create',
    description: '为网盘中的指定文件生成独立下载直链（如 https://drive.example.com/d/<短码>），打开即直接下载且不暴露网盘入口。',
    inputSchema: {
      type: 'object',
      properties: {
        path: { type: 'string', description: '文件相对路径' },
        expiresInHours: { type: 'integer', description: '有效期小时数（0 或留空表示永久有效，例如 24 为 1 天，168 为 7 天）' },
        forceNew: { type: 'boolean', description: '是否强制生成新短码（默认 false，复用已有有效直链）' },
      },
      required: ['path'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_share_list',
    description: '查看当前有效的分享直链列表（含短码、文件路径、下载次数与过期时间）。',
    inputSchema: {
      type: 'object',
      properties: {
        path: { type: 'string', description: '可选：仅筛选某个文件的分享直链' },
      },
      additionalProperties: false,
    },
  },
  {
    name: 'drive_share_revoke',
    description: '立即撤销指定的分享直链，使其失效返回 404。',
    inputSchema: {
      type: 'object',
      properties: {
        token: { type: 'string', description: '分享直链短码（token）' },
      },
      required: ['token'],
      additionalProperties: false,
    },
  },
  {
    name: 'drive_audit_log',
    description: '查看网盘近期操作日志（上传、新建目录、重命名、移动、删除、管理员操作及时间戳）。',
    inputSchema: {
      type: 'object',
      properties: {
        limit: { type: 'integer', description: '返回最近条数（默认 50）' },
      },
      additionalProperties: false,
    },
  },
];

let cachedClient = null;
function getClient() {
  if (!cachedClient) {
    cachedClient = new DriveAdminClient({
      baseUrl: process.env.ZDRIVE_URL,
      adminPath: process.env.ZDRIVE_ADMIN_PATH,
      adminSecret: process.env.ZDRIVE_ADMIN_SECRET,
    });
  }
  return cachedClient;
}

export async function dispatchTool(name, args = {}, clientOverride = null) {
  const client = clientOverride || getClient();
  switch (name) {
    case 'drive_status':
      return client.rpc('status', {});
    case 'drive_list':
      return client.rpc('list', {
        path: args.path || '',
        recursive: Boolean(args.recursive),
        maxDepth: args.maxDepth || 8,
      });
    case 'drive_search':
      return client.rpc('search', {
        query: args.query,
        path: args.path || '',
        limit: args.limit || 200,
      });
    case 'drive_read_text':
      return client.rpc('read_text', {
        path: args.path,
        maxBytes: args.maxBytes || 524288,
      });
    case 'drive_write_text':
      return client.rpc('write_text', {
        path: args.path,
        content: args.content,
        overwrite: Boolean(args.overwrite),
      });
    case 'drive_upload_file':
      return client.uploadLocalFile(args.localPath, args.remotePath, Boolean(args.overwrite));
    case 'drive_download_file':
      return client.downloadToLocal(args.remotePath, args.localPath);
    case 'drive_mkdir':
      return client.rpc('mkdir', { path: args.path });
    case 'drive_move_or_rename':
      return client.rpc('move_batch', { items: args.items || [] });
    case 'drive_delete':
      return client.rpc('delete', { path: args.path, permanent: Boolean(args.permanent) });
    case 'drive_trash_list':
      return client.rpc('trash_list', {});
    case 'drive_trash_restore':
      return client.rpc('trash_restore', { id: args.id, targetDir: args.targetDir || '' });
    case 'drive_trash_purge':
      return client.rpc('trash_purge', { id: args.id || '', all: Boolean(args.all) });
    case 'drive_share_create': {
      const data = await client.rpc('share_create', {
        path: args.path,
        expiresInHours: args.expiresInHours || 0,
        forceNew: Boolean(args.forceNew),
      });
      return {
        ...data,
        directUrl: `${client.baseUrl}${data.directPath}`,
      };
    }
    case 'drive_share_list': {
      const data = await client.rpc('share_list', { path: args.path || '' });
      const prefix = data.sharePrefix || '/d';
      return {
        ...data,
        shares: (data.shares || []).map((s) => ({
          ...s,
          directUrl: `${client.baseUrl}${prefix}/${s.token}`,
        })),
      };
    }
    case 'drive_share_revoke':
      return client.rpc('share_revoke', { token: args.token });
    case 'drive_audit_log':
      return client.rpc('audit_log', { limit: args.limit || 50 });
    default:
      throw new Error(`Unknown tool: ${name}`);
  }
}

export async function handleJsonRpcMessage(msg, clientOverride = null) {
  if (!msg || typeof msg !== 'object') return null;
  const { id, method, params } = msg;

  // Notifications have no id and expect no reply
  if (id === undefined || id === null) {
    return null;
  }

  try {
    switch (method) {
      case 'initialize':
        return {
          jsonrpc: '2.0',
          id,
          result: {
            protocolVersion: (params && params.protocolVersion) || '2024-11-05',
            capabilities: { tools: {} },
            serverInfo: { name: 'zdrive-mcp', version: '1.1.0' },
          },
        };
      case 'ping':
        return { jsonrpc: '2.0', id, result: {} };
      case 'tools/list':
        return { jsonrpc: '2.0', id, result: { tools: TOOLS } };
      case 'tools/call': {
        const toolName = params && params.name;
        const toolArgs = (params && params.arguments) || {};
        try {
          const data = await dispatchTool(toolName, toolArgs, clientOverride);
          return {
            jsonrpc: '2.0',
            id,
            result: {
              content: [{ type: 'text', text: JSON.stringify(data, null, 2) }],
              isError: false,
            },
          };
        } catch (err) {
          return {
            jsonrpc: '2.0',
            id,
            result: {
              content: [{ type: 'text', text: `Error: ${err.message}` }],
              isError: true,
            },
          };
        }
      }
      default:
        return {
          jsonrpc: '2.0',
          id,
          error: { code: -32601, message: `Method not found: ${method}` },
        };
    }
  } catch (err) {
    return {
      jsonrpc: '2.0',
      id,
      error: { code: -32603, message: err.message || 'Internal error' },
    };
  }
}

function startStdioServer() {
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  rl.on('line', async (line) => {
    const trimmed = line.trim();
    if (!trimmed) return;
    let parsed;
    try {
      parsed = JSON.parse(trimmed);
    } catch (_) {
      process.stdout.write(JSON.stringify({
        jsonrpc: '2.0',
        id: null,
        error: { code: -32700, message: 'Parse error' },
      }) + '\n');
      return;
    }
    const resp = await handleJsonRpcMessage(parsed);
    if (resp) {
      process.stdout.write(JSON.stringify(resp) + '\n');
    }
  });
}

// Run stdio loop only when invoked directly as main script
if (process.argv[1] && import.meta.url === `file://${fs.realpathSync(process.argv[1])}`) {
  startStdioServer();
}
