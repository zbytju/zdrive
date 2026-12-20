(function () {
  'use strict';

  const cfg = window.__ZDRIVE_CONFIG__ || { basePath: '/team-drive', siteTitle: '小组共享网盘', maxUploadBytes: 524288000 };
  const BASE = (cfg.basePath || '').replace(/\/+$/, '');

  const state = {
    path: '',
    entries: [],
    filter: 'all',
    search: '',
    sort: localStorage.getItem('zdrive_sort') || 'name-asc',
    view: localStorage.getItem('zdrive_view') || 'list',
    theme: localStorage.getItem('zdrive_theme') || 'auto',
    previewEntry: null,
    previewRawText: '',
    previewMdMode: true,
    dragDepth: 0,
  };

  const els = {
    sidebar: document.getElementById('sidebar'),
    sidebarBackdrop: document.getElementById('sidebarBackdrop'),
    btnMenu: document.getElementById('btnMenu'),
    btnUpload: document.getElementById('btnUpload'),
    btnMkdir: document.getElementById('btnMkdir'),
    fileInput: document.getElementById('fileInput'),
    breadcrumbs: document.getElementById('breadcrumbs'),
    searchInput: document.getElementById('searchInput'),
    sortSelect: document.getElementById('sortSelect'),
    btnViewList: document.getElementById('btnViewList'),
    btnViewGrid: document.getElementById('btnViewGrid'),
    btnRefresh: document.getElementById('btnRefresh'),
    btnTheme: document.getElementById('btnTheme'),
    themeIconSun: document.getElementById('themeIconSun'),
    themeIconMoon: document.getElementById('themeIconMoon'),
    quotaText: document.getElementById('quotaText'),
    quotaBarFill: document.getElementById('quotaBarFill'),
    quotaHint: document.getElementById('quotaHint'),
    itemSummary: document.getElementById('itemSummary'),
    fileContainer: document.getElementById('fileContainer'),
    emptyState: document.getElementById('emptyState'),
    emptyTitle: document.getElementById('emptyTitle'),
    dropZone: document.getElementById('dropZone'),
    dropOverlay: document.getElementById('dropOverlay'),
    uploadPanel: document.getElementById('uploadPanel'),
    uploadPanelTitle: document.getElementById('uploadPanelTitle'),
    uploadList: document.getElementById('uploadList'),
    btnCloseUploadPanel: document.getElementById('btnCloseUploadPanel'),
    previewModal: document.getElementById('previewModal'),
    previewTitle: document.getElementById('previewTitle'),
    previewMeta: document.getElementById('previewMeta'),
    previewBody: document.getElementById('previewBody'),
    btnMdToggle: document.getElementById('btnMdToggle'),
    btnPreviewShare: document.getElementById('btnPreviewShare'),
    btnPreviewNewTab: document.getElementById('btnPreviewNewTab'),
    btnPreviewDownload: document.getElementById('btnPreviewDownload'),
    btnClosePreview: document.getElementById('btnClosePreview'),
    dialogModal: document.getElementById('dialogModal'),
    dialogTitle: document.getElementById('dialogTitle'),
    dialogBody: document.getElementById('dialogBody'),
    btnCloseDialog: document.getElementById('btnCloseDialog'),
    btnDialogCancel: document.getElementById('btnDialogCancel'),
    btnDialogConfirm: document.getElementById('btnDialogConfirm'),
    toastContainer: document.getElementById('toastContainer'),
  };

  function apiURL(sub) {
    return `${BASE}/api${sub}`;
  }

  function rawURL(filePath, download) {
    const q = new URLSearchParams({ path: filePath });
    if (download) q.set('download', '1');
    return `${BASE}/api/raw?${q.toString()}`;
  }

  function formatBytes(bytes) {
    if (!bytes || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
    const val = bytes / Math.pow(1024, i);
    return `${val >= 100 || i === 0 ? Math.round(val) : val.toFixed(1)} ${units[i]}`;
  }

  function formatTime(unixSec) {
    if (!unixSec) return '-';
    const d = new Date(unixSec * 1000);
    const pad = (n) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
  }

  function escapeHTML(str) {
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function showToast(msg, isError) {
    const el = document.createElement('div');
    el.className = 'toast' + (isError ? ' error' : '');
    el.textContent = msg;
    els.toastContainer.appendChild(el);
    setTimeout(() => el.remove(), isError ? 3800 : 2400);
  }

  // Theme management
  function applyTheme() {
    let resolved = state.theme;
    if (resolved === 'auto') {
      resolved = window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
    }
    document.documentElement.setAttribute('data-theme', resolved);
    els.themeIconSun.hidden = resolved === 'dark';
    els.themeIconMoon.hidden = resolved !== 'dark';
  }

  function toggleTheme() {
    const current = document.documentElement.getAttribute('data-theme');
    state.theme = current === 'dark' ? 'light' : 'dark';
    localStorage.setItem('zdrive_theme', state.theme);
    applyTheme();
  }

  // Mobile sidebar
  function closeSidebar() {
    els.sidebar.classList.remove('open');
    els.sidebarBackdrop.hidden = true;
  }

  function openSidebar() {
    els.sidebar.classList.add('open');
    els.sidebarBackdrop.hidden = false;
  }

  // SVG icon helper
  function getIconInfo(entry) {
    if (entry.isDir) {
      return {
        cls: 'icon-folder',
        svg: '<svg viewBox="0 0 24 24" fill="currentColor" opacity="0.9"><path d="M10 4H4a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-8l-2-2z"/></svg>',
      };
    }
    switch (entry.previewType) {
      case 'image':
        return {
          cls: 'icon-image',
          svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9"><rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><polyline points="21 15 16 10 5 21"/></svg>',
        };
      case 'pdf':
        return {
          cls: 'icon-pdf',
          svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><path d="M9 15h6"/></svg>',
        };
      case 'video':
        return {
          cls: 'icon-video',
          svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9"><rect x="2" y="4" width="20" height="16" rx="2"/><polygon points="10 9 15 12 10 15 10 9" fill="currentColor"/></svg>',
        };
      case 'audio':
        return {
          cls: 'icon-audio',
          svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9"><path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/></svg>',
        };
      case 'markdown':
      case 'text':
        return {
          cls: 'icon-text',
          svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="16" y1="13" x2="8" y2="13"/><line x1="16" y1="17" x2="8" y2="17"/></svg>',
        };
      default:
        return {
          cls: 'icon-file',
          svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9"><path d="M13 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z"/><polyline points="13 2 13 9 20 9"/></svg>',
        };
    }
  }

  async function apiJSON(sub, options) {
    const resp = await fetch(apiURL(sub), options);
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      throw new Error(data.error || `请求失败 (${resp.status})`);
    }
    return data;
  }

  async function loadInfo() {
    try {
      const info = await apiJSON('/info');
      const pct = info.quotaBytes > 0 ? Math.min(100, (info.usedBytes / info.quotaBytes) * 100) : 0;
      els.quotaText.textContent = `${formatBytes(info.usedBytes)} / ${formatBytes(info.quotaBytes)}`;
      els.quotaBarFill.style.width = `${pct.toFixed(1)}%`;
      els.quotaBarFill.classList.toggle('warn', pct >= 80 && pct < 95);
      els.quotaBarFill.classList.toggle('full', pct >= 95);
      els.quotaHint.textContent = `单文件上限 ${formatBytes(info.maxUploadBytes)} · 删除将暂存回收站`;
    } catch (_) {
      els.quotaText.textContent = '-';
    }
  }

  async function loadDirectory(targetPath, pushHash) {
    const clean = (targetPath || '').replace(/^\/+|\/+$/g, '');
    state.path = clean;
    if (pushHash !== false) {
      const nextHash = clean ? `#path=${encodeURIComponent(clean)}` : '#';
      if (window.location.hash !== nextHash) {
        window.location.hash = nextHash;
      }
    }
    renderBreadcrumbs();
    try {
      const data = await apiJSON(`/list?path=${encodeURIComponent(clean)}`);
      state.entries = Array.isArray(data.entries) ? data.entries : [];
      renderFiles();
    } catch (err) {
      showToast(err.message, true);
      if (clean !== '') {
        loadDirectory('', true);
      }
    }
  }

  function renderBreadcrumbs() {
    els.breadcrumbs.innerHTML = '';
    const rootBtn = document.createElement('button');
    rootBtn.type = 'button';
    rootBtn.className = 'crumb-btn' + (state.path === '' ? ' current' : '');
    rootBtn.textContent = '全部文件';
    if (state.path !== '') {
      rootBtn.addEventListener('click', () => loadDirectory(''));
    }
    els.breadcrumbs.appendChild(rootBtn);

    if (!state.path) return;
    const parts = state.path.split('/');
    let acc = '';
    parts.forEach((seg, idx) => {
      acc = acc ? `${acc}/${seg}` : seg;
      const sep = document.createElement('span');
      sep.className = 'crumb-sep';
      sep.textContent = '/';
      els.breadcrumbs.appendChild(sep);

      const isLast = idx === parts.length - 1;
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'crumb-btn' + (isLast ? ' current' : '');
      btn.textContent = seg;
      btn.title = seg;
      if (!isLast) {
        const dest = acc;
        btn.addEventListener('click', () => loadDirectory(dest));
      }
      els.breadcrumbs.appendChild(btn);
    });
  }

  function getFilteredSortedEntries() {
    const q = state.search.trim().toLowerCase();
    let list = state.entries.filter((e) => {
      if (q && !e.name.toLowerCase().includes(q)) return false;
      if (state.filter === 'all') return true;
      if (e.isDir) return true;
      if (state.filter === 'image') return e.previewType === 'image';
      if (state.filter === 'doc') return e.previewType === 'pdf' || e.previewType === 'text' || e.previewType === 'markdown';
      if (state.filter === 'media') return e.previewType === 'video' || e.previewType === 'audio';
      return true;
    });

    list = list.slice().sort((a, b) => {
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
      if (state.sort === 'time-desc') return (b.modTime || 0) - (a.modTime || 0);
      if (state.sort === 'size-desc') return (b.size || 0) - (a.size || 0);
      return a.name.localeCompare(b.name, 'zh-CN', { numeric: true, sensitivity: 'base' });
    });
    return list;
  }

  function createActionButtons(entry) {
    const wrap = document.createElement('div');
    wrap.className = state.view === 'grid' ? 'grid-actions' : 'file-actions';

    if (!entry.isDir && entry.previewType) {
      const btnPrev = document.createElement('button');
      btnPrev.type = 'button';
      btnPrev.className = 'row-action';
      btnPrev.title = '在线预览';
      btnPrev.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>';
      btnPrev.addEventListener('click', (ev) => { ev.stopPropagation(); openPreview(entry); });
      wrap.appendChild(btnPrev);
    }

    if (!entry.isDir) {
      const aDown = document.createElement('a');
      aDown.className = 'row-action';
      aDown.href = rawURL(entry.path, true);
      aDown.download = entry.name;
      aDown.title = '下载';
      aDown.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>';
      aDown.addEventListener('click', (ev) => ev.stopPropagation());
      wrap.appendChild(aDown);

      const btnShare = document.createElement('button');
      btnShare.type = 'button';
      btnShare.className = 'row-action';
      btnShare.title = '分享下载直链';
      btnShare.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/></svg>';
      btnShare.addEventListener('click', (ev) => { ev.stopPropagation(); openShareDialog(entry); });
      wrap.appendChild(btnShare);
    }

    const btnRen = document.createElement('button');
    btnRen.type = 'button';
    btnRen.className = 'row-action';
    btnRen.title = '重命名';
    btnRen.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.121 2.121 0 0 1 3 3L7 19l-4 1 1-4L16.5 3.5z"/></svg>';
    btnRen.addEventListener('click', (ev) => { ev.stopPropagation(); openRenameDialog(entry); });
    wrap.appendChild(btnRen);

    const btnMove = document.createElement('button');
    btnMove.type = 'button';
    btnMove.className = 'row-action';
    btnMove.title = '移动到...';
    btnMove.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/><polyline points="12 11 15 14 12 17"/><line x1="9" y1="14" x2="15" y2="14"/></svg>';
    btnMove.addEventListener('click', (ev) => { ev.stopPropagation(); openMoveDialog(entry); });
    wrap.appendChild(btnMove);

    const btnDel = document.createElement('button');
    btnDel.type = 'button';
    btnDel.className = 'row-action danger';
    btnDel.title = '移入回收站';
    btnDel.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/><path d="M10 11v6"/><path d="M14 11v6"/></svg>';
    btnDel.addEventListener('click', (ev) => { ev.stopPropagation(); openDeleteDialog(entry); });
    wrap.appendChild(btnDel);

    return wrap;
  }

  function handleEntryClick(entry) {
    if (entry.isDir) {
      loadDirectory(entry.path);
    } else if (entry.previewType) {
      openPreview(entry);
    } else {
      window.location.href = rawURL(entry.path, true);
    }
  }

  function renderFiles() {
    const items = getFilteredSortedEntries();
    const dirCount = items.filter((i) => i.isDir).length;
    const fileCount = items.length - dirCount;
    els.itemSummary.textContent = `共 ${dirCount} 个文件夹，${fileCount} 个文件`;

    els.fileContainer.innerHTML = '';
    if (items.length === 0) {
      els.emptyState.hidden = false;
      els.emptyTitle.textContent = state.search || state.filter !== 'all'
        ? '没有符合筛选条件的文件'
        : '这个文件夹还是空的';
      return;
    }
    els.emptyState.hidden = true;

    if (state.view === 'grid') {
      const grid = document.createElement('div');
      grid.className = 'file-grid';
      items.forEach((entry) => {
        const card = document.createElement('div');
        card.className = 'grid-card';

        const thumb = document.createElement('div');
        thumb.className = 'grid-thumb';
        if (!entry.isDir && entry.previewType === 'image') {
          const img = document.createElement('img');
          img.src = rawURL(entry.path, false);
          img.alt = entry.name;
          img.loading = 'lazy';
          thumb.appendChild(img);
        } else {
          const icon = getIconInfo(entry);
          const ic = document.createElement('div');
          ic.className = `file-icon ${icon.cls}`;
          ic.innerHTML = icon.svg;
          thumb.appendChild(ic);
        }
        thumb.addEventListener('click', () => handleEntryClick(entry));

        const info = document.createElement('div');
        info.className = 'grid-info';
        const nm = document.createElement('div');
        nm.className = 'grid-name';
        nm.textContent = entry.name;
        nm.title = entry.name;
        const sub = document.createElement('div');
        sub.className = 'grid-sub';
        sub.textContent = entry.isDir ? '文件夹' : formatBytes(entry.size);
        info.appendChild(nm);
        info.appendChild(sub);
        info.addEventListener('click', () => handleEntryClick(entry));

        card.appendChild(thumb);
        card.appendChild(info);
        card.appendChild(createActionButtons(entry));
        grid.appendChild(card);
      });
      els.fileContainer.appendChild(grid);
      return;
    }

    // List View
    const table = document.createElement('div');
    table.className = 'file-table';

    const head = document.createElement('div');
    head.className = 'file-row file-head';
    head.innerHTML = '<div>名称</div><div>大小</div><div>修改时间</div><div style="text-align:right">操作</div>';
    table.appendChild(head);

    items.forEach((entry) => {
      const row = document.createElement('div');
      row.className = 'file-row';

      const nameCell = document.createElement('div');
      nameCell.className = 'file-name-cell';
      const icon = getIconInfo(entry);
      const ic = document.createElement('div');
      ic.className = `file-icon ${icon.cls}`;
      ic.innerHTML = icon.svg;
      const nm = document.createElement('span');
      nm.className = 'file-name-text';
      nm.textContent = entry.name;
      nm.title = entry.name;
      nameCell.appendChild(ic);
      nameCell.appendChild(nm);
      nameCell.addEventListener('click', () => handleEntryClick(entry));

      const sizeCell = document.createElement('div');
      sizeCell.className = 'file-meta-cell';
      sizeCell.textContent = entry.isDir ? '-' : formatBytes(entry.size);

      const timeCell = document.createElement('div');
      timeCell.className = 'file-meta-cell';
      timeCell.textContent = formatTime(entry.modTime);

      row.appendChild(nameCell);
      row.appendChild(sizeCell);
      row.appendChild(timeCell);
      row.appendChild(createActionButtons(entry));
      table.appendChild(row);
    });

    els.fileContainer.appendChild(table);
  }

  // Safe minimal Markdown renderer (strictly escapes HTML first)
  function renderSafeMarkdown(text) {
    const lines = escapeHTML(text).split('\n');
    let html = '';
    let inCode = false;
    let inList = false;

    const closeList = () => {
      if (inList) {
        html += '</ul>';
        inList = false;
      }
    };

    const inlineFormat = (s) => s
      .replace(/`([^`]+)`/g, '<code>$1</code>')
      .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
      .replace(/\*([^*]+)\*/g, '<em>$1</em>');

    for (const rawLine of lines) {
      if (rawLine.startsWith('```')) {
        closeList();
        if (!inCode) {
          html += '<pre><code>';
          inCode = true;
        } else {
          html += '</code></pre>';
          inCode = false;
        }
        continue;
      }
      if (inCode) {
        html += rawLine + '\n';
        continue;
      }
      const line = rawLine.trim();
      if (!line) {
        closeList();
        continue;
      }
      if (/^###\s+/.test(line)) {
        closeList();
        html += `<h3>${inlineFormat(line.replace(/^###\s+/, ''))}</h3>`;
      } else if (/^##\s+/.test(line)) {
        closeList();
        html += `<h2>${inlineFormat(line.replace(/^##\s+/, ''))}</h2>`;
      } else if (/^#\s+/.test(line)) {
        closeList();
        html += `<h1>${inlineFormat(line.replace(/^#\s+/, ''))}</h1>`;
      } else if (/^[-*]\s+/.test(line)) {
        if (!inList) {
          html += '<ul>';
          inList = true;
        }
        html += `<li>${inlineFormat(line.replace(/^[-*]\s+/, ''))}</li>`;
      } else {
        closeList();
        html += `<p>${inlineFormat(line)}</p>`;
      }
    }
    closeList();
    if (inCode) html += '</code></pre>';
    return html;
  }

  // Preview modal
  async function openPreview(entry) {
    state.previewEntry = entry;
    els.previewTitle.textContent = entry.name;
    els.previewMeta.textContent = `${formatBytes(entry.size)} · ${formatTime(entry.modTime)}`;
    const inlineSrc = rawURL(entry.path, false);
    const dlSrc = rawURL(entry.path, true);
    els.btnPreviewNewTab.href = inlineSrc;
    els.btnPreviewDownload.href = dlSrc;
    els.btnPreviewDownload.download = entry.name;
    els.btnMdToggle.hidden = true;
    els.previewBody.innerHTML = '<div class="muted-text">加载预览中...</div>';
    els.previewModal.hidden = false;

    if (entry.previewType === 'image') {
      const img = document.createElement('img');
      img.src = inlineSrc;
      img.alt = entry.name;
      els.previewBody.innerHTML = '';
      els.previewBody.appendChild(img);
    } else if (entry.previewType === 'pdf') {
      const iframe = document.createElement('iframe');
      iframe.src = inlineSrc;
      iframe.title = entry.name;
      els.previewBody.innerHTML = '';
      els.previewBody.appendChild(iframe);
    } else if (entry.previewType === 'video') {
      const video = document.createElement('video');
      video.src = inlineSrc;
      video.controls = true;
      video.playsInline = true;
      video.preload = 'metadata';
      els.previewBody.innerHTML = '';
      els.previewBody.appendChild(video);
    } else if (entry.previewType === 'audio') {
      const card = document.createElement('div');
      card.className = 'preview-audio-card';
      const title = document.createElement('div');
      title.style.fontWeight = '600';
      title.textContent = entry.name;
      const audio = document.createElement('audio');
      audio.src = inlineSrc;
      audio.controls = true;
      audio.preload = 'metadata';
      card.appendChild(title);
      card.appendChild(audio);
      els.previewBody.innerHTML = '';
      els.previewBody.appendChild(card);
    } else if (entry.previewType === 'text' || entry.previewType === 'markdown') {
      if (entry.size > 1024 * 1024) {
        els.previewBody.innerHTML = '<div class="muted-text">文本文件超过 1MB，建议点击右上角「下载」后查看。</div>';
        return;
      }
      try {
        const resp = await fetch(inlineSrc);
        const text = await resp.text();
        state.previewRawText = text;
        if (entry.previewType === 'markdown') {
          state.previewMdMode = true;
          els.btnMdToggle.hidden = false;
          els.btnMdToggle.textContent = '查看源码';
          renderTextPreview(true);
        } else {
          renderTextPreview(false);
        }
      } catch (_) {
        els.previewBody.innerHTML = '<div class="muted-text">预览加载失败</div>';
      }
    }
  }

  function renderTextPreview(asMarkdown) {
    els.previewBody.innerHTML = '';
    if (asMarkdown) {
      const div = document.createElement('div');
      div.className = 'preview-markdown';
      div.innerHTML = renderSafeMarkdown(state.previewRawText);
      els.previewBody.appendChild(div);
    } else {
      const pre = document.createElement('pre');
      pre.className = 'preview-text';
      pre.textContent = state.previewRawText;
      els.previewBody.appendChild(pre);
    }
  }

  function closePreview() {
    state.previewEntry = null;
    els.previewModal.hidden = true;
    els.previewBody.innerHTML = '';
  }

  async function copyText(text) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (_) {}
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try { ok = document.execCommand('copy'); } catch (_) {}
    ta.remove();
    return ok;
  }

  async function openShareDialog(entry) {
    let shareData;
    try {
      shareData = await apiJSON('/share', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path: entry.path, expiresInHours: 0, forceNew: false }),
      });
    } catch (err) {
      return showToast(err.message, true);
    }

    const renderShareBody = (data) => {
      const fullUrl = `${window.location.origin}${data.url}`;
      const share = data.share;

      const wrap = document.createElement('div');
      wrap.className = 'share-box';

      const desc = document.createElement('p');
      desc.className = 'share-meta';
      desc.textContent = `打开此链接将直接触发下载「${entry.name}」，不会进入网盘界面，也不会暴露小组入口网址。`;

      const row = document.createElement('div');
      row.className = 'share-url-row';

      const input = document.createElement('input');
      input.className = 'text-input';
      input.readOnly = true;
      input.value = fullUrl;
      input.addEventListener('focus', () => input.select());

      const btnCopy = document.createElement('button');
      btnCopy.type = 'button';
      btnCopy.className = 'btn btn-primary btn-sm';
      btnCopy.style.flexShrink = '0';
      btnCopy.textContent = '复制直链';
      btnCopy.addEventListener('click', async () => {
        const ok = await copyText(fullUrl);
        showToast(ok ? '下载直链已复制' : '请手动选中链接复制', !ok);
      });

      row.appendChild(input);
      row.appendChild(btnCopy);

      const status = document.createElement('p');
      status.className = 'share-meta';
      const expText = share.expiresAt ? `有效期至 ${formatTime(share.expiresAt)}` : '永久有效';
      status.textContent = `${expText} · 已下载 ${share.downloads || 0} 次`;

      const controls = document.createElement('div');
      controls.className = 'share-controls';

      const left = document.createElement('div');
      left.className = 'share-controls-left';

      const sel = document.createElement('select');
      sel.className = 'sort-select';
      sel.innerHTML = '<option value="0">永久有效</option><option value="24">1 天有效</option><option value="168">7 天有效</option><option value="720">30 天有效</option>';

      const btnRegen = document.createElement('button');
      btnRegen.type = 'button';
      btnRegen.className = 'btn btn-secondary btn-sm';
      btnRegen.textContent = '生成新直链';
      btnRegen.addEventListener('click', async () => {
        try {
          const next = await apiJSON('/share', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              path: entry.path,
              expiresInHours: Number(sel.value) || 0,
              forceNew: true,
            }),
          });
          const nextUrl = `${window.location.origin}${next.url}`;
          await copyText(nextUrl);
          showToast('已生成并复制新直链');
          els.dialogBody.innerHTML = '';
          els.dialogBody.appendChild(renderShareBody(next));
        } catch (err) {
          showToast(err.message, true);
        }
      });

      left.appendChild(sel);
      left.appendChild(btnRegen);

      const btnRevoke = document.createElement('button');
      btnRevoke.type = 'button';
      btnRevoke.className = 'btn btn-ghost btn-sm';
      btnRevoke.style.color = 'var(--danger)';
      btnRevoke.textContent = '撤销此直链';
      btnRevoke.addEventListener('click', async () => {
        try {
          await apiJSON('/share/revoke', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ token: share.token }),
          });
          closeDialog();
          showToast('已撤销该分享直链');
        } catch (err) {
          showToast(err.message, true);
        }
      });

      controls.appendChild(left);
      controls.appendChild(btnRevoke);

      wrap.appendChild(desc);
      wrap.appendChild(row);
      wrap.appendChild(status);
      wrap.appendChild(controls);
      return wrap;
    };

    const initialUrl = `${window.location.origin}${shareData.url}`;
    const copied = await copyText(initialUrl);
    if (copied) {
      showToast('下载直链已复制到剪贴板');
    }

    openDialog({
      title: '分享下载直链',
      bodyEl: renderShareBody(shareData),
      confirmText: '完成',
      onConfirm: closeDialog,
    });
  }

  // Reusable dialog
  let dialogConfirmHandler = null;

  function openDialog({ title, bodyEl, confirmText, danger, onConfirm }) {
    els.dialogTitle.textContent = title;
    els.dialogBody.innerHTML = '';
    els.dialogBody.appendChild(bodyEl);
    els.btnDialogConfirm.textContent = confirmText || '确定';
    els.btnDialogConfirm.className = danger ? 'btn btn-danger' : 'btn btn-primary';
    dialogConfirmHandler = onConfirm;
    els.dialogModal.hidden = false;
  }

  function closeDialog() {
    els.dialogModal.hidden = true;
    dialogConfirmHandler = null;
  }

  function openMkdirDialog() {
    const wrap = document.createElement('div');
    const label = document.createElement('label');
    label.className = 'field-label';
    label.textContent = '文件夹名称';
    const input = document.createElement('input');
    input.className = 'text-input';
    input.placeholder = '例如：实验报告';
    wrap.appendChild(label);
    wrap.appendChild(input);

    openDialog({
      title: '新建文件夹',
      bodyEl: wrap,
      confirmText: '创建',
      onConfirm: async () => {
        const name = input.value.trim();
        if (!name) return showToast('请输入文件夹名称', true);
        try {
          await apiJSON('/mkdir', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path: state.path, name }),
          });
          closeDialog();
          showToast('文件夹已创建');
          loadDirectory(state.path, false);
          loadInfo();
        } catch (err) {
          showToast(err.message, true);
        }
      },
    });
    setTimeout(() => input.focus(), 20);
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && dialogConfirmHandler) dialogConfirmHandler();
    });
  }

  function openRenameDialog(entry) {
    const wrap = document.createElement('div');
    const label = document.createElement('label');
    label.className = 'field-label';
    label.textContent = '新名称';
    const input = document.createElement('input');
    input.className = 'text-input';
    input.value = entry.name;
    wrap.appendChild(label);
    wrap.appendChild(input);

    openDialog({
      title: '重命名',
      bodyEl: wrap,
      confirmText: '保存',
      onConfirm: async () => {
        const newName = input.value.trim();
        if (!newName) return showToast('名称不能为空', true);
        try {
          await apiJSON('/rename', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path: entry.path, newName }),
          });
          closeDialog();
          showToast('重命名成功');
          loadDirectory(state.path, false);
        } catch (err) {
          showToast(err.message, true);
        }
      },
    });
    setTimeout(() => {
      input.focus();
      const dot = entry.isDir ? -1 : entry.name.lastIndexOf('.');
      input.setSelectionRange(0, dot > 0 ? dot : entry.name.length);
    }, 20);
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && dialogConfirmHandler) dialogConfirmHandler();
    });
  }

  async function openMoveDialog(entry) {
    let dirs = [''];
    try {
      const data = await apiJSON('/dirs');
      dirs = Array.isArray(data.dirs) ? data.dirs : [''];
    } catch (err) {
      return showToast(err.message, true);
    }

    let selectedDir = state.path;
    const wrap = document.createElement('div');
    const label = document.createElement('div');
    label.className = 'field-label';
    label.textContent = `选择「${entry.name}」的目标文件夹`;
    const picker = document.createElement('div');
    picker.className = 'dir-picker';

    const renderOptions = () => {
      picker.innerHTML = '';
      dirs.forEach((d) => {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'dir-option' + (d === selectedDir ? ' selected' : '');
        const invalidSelf = entry.isDir && (d === entry.path || d.startsWith(entry.path + '/'));
        btn.disabled = invalidSelf;
        btn.textContent = d === '' ? '全部文件（根目录）' : `/${d}`;
        btn.addEventListener('click', () => {
          selectedDir = d;
          renderOptions();
        });
        picker.appendChild(btn);
      });
    };
    renderOptions();

    wrap.appendChild(label);
    wrap.appendChild(picker);

    openDialog({
      title: '移动项目',
      bodyEl: wrap,
      confirmText: '移动到这里',
      onConfirm: async () => {
        try {
          await apiJSON('/move', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ from: entry.path, toDir: selectedDir }),
          });
          closeDialog();
          showToast('移动成功');
          loadDirectory(state.path, false);
        } catch (err) {
          showToast(err.message, true);
        }
      },
    });
  }

  function openDeleteDialog(entry) {
    const p = document.createElement('p');
    p.style.margin = '0';
    p.style.lineHeight = '1.6';
    p.textContent = `确定将「${entry.name}」移入回收站吗？文件会从小组共享列表中隐藏，如需误删找回可联系管理员恢复。`;

    openDialog({
      title: '移入回收站',
      bodyEl: p,
      confirmText: '确认移入回收站',
      danger: true,
      onConfirm: async () => {
        try {
          await apiJSON('/delete', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path: entry.path }),
          });
          closeDialog();
          showToast(`已将「${entry.name}」移入回收站`);
          loadDirectory(state.path, false);
          loadInfo();
        } catch (err) {
          showToast(err.message, true);
        }
      },
    });
  }

  // Streaming upload queue
  function uploadFiles(fileList) {
    const files = Array.from(fileList || []);
    if (files.length === 0) return;
    els.uploadPanel.hidden = false;

    const targetDir = state.path;
    files.forEach((file) => {
      const item = document.createElement('div');
      item.className = 'upload-item';
      const top = document.createElement('div');
      top.className = 'upload-item-top';
      const nameEl = document.createElement('span');
      nameEl.className = 'upload-item-name';
      nameEl.textContent = file.name;
      nameEl.title = file.name;
      const statusEl = document.createElement('span');
      statusEl.className = 'upload-item-status';
      statusEl.textContent = '准备中';
      top.appendChild(nameEl);
      top.appendChild(statusEl);

      const bar = document.createElement('div');
      bar.className = 'upload-bar';
      const inner = document.createElement('div');
      inner.className = 'upload-bar-inner';
      inner.style.width = '0%';
      bar.appendChild(inner);

      item.appendChild(top);
      item.appendChild(bar);
      els.uploadList.prepend(item);

      if (cfg.maxUploadBytes && file.size > cfg.maxUploadBytes) {
        statusEl.textContent = `超上限 (${formatBytes(cfg.maxUploadBytes)})`;
        statusEl.classList.add('err');
        return;
      }

      const form = new FormData();
      form.append('file', file, file.name);

      const xhr = new XMLHttpRequest();
      xhr.open('POST', apiURL(`/upload?path=${encodeURIComponent(targetDir)}`), true);
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable) {
          const pct = Math.round((ev.loaded / ev.total) * 100);
          inner.style.width = `${pct}%`;
          statusEl.textContent = `${pct}%`;
        }
      };
      xhr.onload = () => {
        let data = {};
        try { data = JSON.parse(xhr.responseText); } catch (_) {}
        if (xhr.status >= 200 && xhr.status < 300) {
          inner.style.width = '100%';
          const first = data.uploaded && data.uploaded[0];
          statusEl.textContent = first && first.renamed ? `已自动重命名为 ${first.entry.name}` : '已完成';
          statusEl.classList.add('ok');
          if (state.path === targetDir) loadDirectory(state.path, false);
          loadInfo();
        } else {
          statusEl.textContent = data.error || `失败 (${xhr.status})`;
          statusEl.classList.add('err');
          showToast(data.error || `上传 ${file.name} 失败`, true);
        }
      };
      xhr.onerror = () => {
        statusEl.textContent = '网络中断';
        statusEl.classList.add('err');
      };
      xhr.send(form);
    });
  }

  // Event bindings
  function bindEvents() {
    els.btnMenu.addEventListener('click', openSidebar);
    els.sidebarBackdrop.addEventListener('click', closeSidebar);
    els.btnTheme.addEventListener('click', toggleTheme);
    els.btnRefresh.addEventListener('click', () => {
      loadDirectory(state.path, false);
      loadInfo();
      showToast('已刷新');
    });

    els.btnUpload.addEventListener('click', () => {
      closeSidebar();
      els.fileInput.value = '';
      els.fileInput.click();
    });
    els.fileInput.addEventListener('change', (e) => uploadFiles(e.target.files));
    els.btnMkdir.addEventListener('click', () => {
      closeSidebar();
      openMkdirDialog();
    });

    els.searchInput.addEventListener('input', (e) => {
      state.search = e.target.value;
      renderFiles();
    });

    els.sortSelect.value = state.sort;
    els.sortSelect.addEventListener('change', (e) => {
      state.sort = e.target.value;
      localStorage.setItem('zdrive_sort', state.sort);
      renderFiles();
    });

    const syncViewButtons = () => {
      els.btnViewList.classList.toggle('active', state.view === 'list');
      els.btnViewGrid.classList.toggle('active', state.view === 'grid');
    };
    syncViewButtons();

    els.btnViewList.addEventListener('click', () => {
      state.view = 'list';
      localStorage.setItem('zdrive_view', 'list');
      syncViewButtons();
      renderFiles();
    });
    els.btnViewGrid.addEventListener('click', () => {
      state.view = 'grid';
      localStorage.setItem('zdrive_view', 'grid');
      syncViewButtons();
      renderFiles();
    });

    document.querySelectorAll('.nav-item[data-filter]').forEach((btn) => {
      btn.addEventListener('click', () => {
        document.querySelectorAll('.nav-item[data-filter]').forEach((b) => b.classList.remove('active'));
        btn.classList.add('active');
        state.filter = btn.dataset.filter;
        closeSidebar();
        renderFiles();
      });
    });

    // Drag and drop
    els.dropZone.addEventListener('dragenter', (e) => {
      e.preventDefault();
      state.dragDepth++;
      els.dropOverlay.hidden = false;
    });
    els.dropZone.addEventListener('dragover', (e) => {
      e.preventDefault();
    });
    els.dropZone.addEventListener('dragleave', (e) => {
      e.preventDefault();
      state.dragDepth = Math.max(0, state.dragDepth - 1);
      if (state.dragDepth === 0) els.dropOverlay.hidden = true;
    });
    els.dropZone.addEventListener('drop', (e) => {
      e.preventDefault();
      state.dragDepth = 0;
      els.dropOverlay.hidden = true;
      if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length > 0) {
        uploadFiles(e.dataTransfer.files);
      }
    });

    // Upload panel close
    els.btnCloseUploadPanel.addEventListener('click', () => {
      els.uploadPanel.hidden = true;
      els.uploadList.innerHTML = '';
    });

    // Preview modal events
    els.btnClosePreview.addEventListener('click', closePreview);
    els.btnPreviewShare.addEventListener('click', () => {
      if (state.previewEntry) openShareDialog(state.previewEntry);
    });
    els.previewModal.addEventListener('click', (e) => {
      if (e.target === els.previewModal) closePreview();
    });
    els.btnMdToggle.addEventListener('click', () => {
      state.previewMdMode = !state.previewMdMode;
      els.btnMdToggle.textContent = state.previewMdMode ? '查看源码' : '渲染预览';
      renderTextPreview(state.previewMdMode);
    });

    // Dialog modal events
    els.btnCloseDialog.addEventListener('click', closeDialog);
    els.btnDialogCancel.addEventListener('click', closeDialog);
    els.dialogModal.addEventListener('click', (e) => {
      if (e.target === els.dialogModal) closeDialog();
    });
    els.btnDialogConfirm.addEventListener('click', () => {
      if (dialogConfirmHandler) dialogConfirmHandler();
    });

    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        if (!els.dialogModal.hidden) closeDialog();
        else if (!els.previewModal.hidden) closePreview();
      }
    });

    window.addEventListener('hashchange', () => {
      const m = window.location.hash.match(/^#path=(.*)$/);
      const hashPath = m ? decodeURIComponent(m[1]) : '';
      if (hashPath !== state.path) {
        loadDirectory(hashPath, false);
      }
    });
  }

  // Boot
  applyTheme();
  bindEvents();
  const initialMatch = window.location.hash.match(/^#path=(.*)$/);
  const initialPath = initialMatch ? decodeURIComponent(initialMatch[1]) : '';
  loadInfo();
  loadDirectory(initialPath, false);
})();
