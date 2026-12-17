package live

import (
	"fmt"
	"html"
	"net/http"
)

// ServeStandaloneUI renders a minimal zero-dependency interactive takeover viewer for direct/local use.
func (m *Manager) ServeStandaloneUI(w http.ResponseWriter, token string) {
	info, ok := m.LookupInfo(token)
	if !ok {
		http.Error(w, "live session not found or expired", http.StatusGone)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'")
	w.WriteHeader(http.StatusOK)

	safeToken := html.EscapeString(info.Token)
	_, _ = fmt.Fprintf(w, standaloneViewerHTML, safeToken, info.RecordControls, safeToken)
}

const standaloneViewerHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>lok-browser Live Takeover</title>
<style>
  * { box-sizing: border-box; }
  body { margin: 0; font-family: system-ui, -apple-system, sans-serif; background: #111318; color: #e5e7eb; display: flex; flex-direction: column; height: 100vh; }
  .bar { display: flex; gap: 8px; align-items: center; padding: 8px 12px; background: #1b1f27; border-bottom: 1px solid #2b313d; flex-wrap: nowrap; overflow-x: auto; flex-shrink: 0; }
  .bar button { background: #2b3240; color: #f3f4f6; border: 1px solid #3c4657; border-radius: 6px; padding: 5px 10px; cursor: pointer; font-size: 13px; flex-shrink: 0; white-space: nowrap; }
  .bar button:hover { background: #394254; }
  .bar input { background: #0f1217; color: #f3f4f6; border: 1px solid #3c4657; border-radius: 6px; padding: 5px 8px; font-size: 13px; flex-shrink: 0; }
  .bar button:disabled { opacity: 0.45; cursor: not-allowed; }
  .bar input:disabled { opacity: 0.45; cursor: not-allowed; }
  .url { flex: 1 1 80px; min-width: 60px; color: #9ca3af; font-size: 12px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .badge { font-size: 12px; padding: 2px 8px; border-radius: 999px; background: #1e3a2f; color: #6ee7b7; flex-shrink: 0; white-space: nowrap; }
  .badge.busy { background: #452c0c; color: #fcd34d; }
  .badge.off { background: #3f2222; color: #fca5a5; }
  .rec-bar { display: none; align-items: center; gap: 6px; padding-left: 8px; border-left: 1px solid #333b4a; flex-shrink: 0; }
  .rec-bar.visible { display: flex; }
  .rec-pill { font-size: 12px; padding: 2px 9px; border-radius: 999px; background: #262c38; color: #d1d5db; border: 1px solid #3c4657; white-space: nowrap; }
  .rec-pill.recording { background: #4c1414; color: #fecaca; border-color: #dc2626; animation: recPulse 1.4s ease-in-out infinite; }
  @keyframes recPulse { 0%%, 100%% { opacity: 1; } 50%% { opacity: 0.65; } }
  .bar button.rec-start { background: #991b1b; border-color: #dc2626; color: #fff; }
  .bar button.rec-start:hover { background: #b91c1c; }
  .bar button.rec-pause { background: #92400e; border-color: #d97706; color: #fef3c7; }
  .bar button.rec-pause:hover { background: #b45309; }
  .stage { position: relative; flex: 1; min-height: 0; display: flex; align-items: center; justify-content: center; overflow: hidden; padding: 8px; outline: none; }
  .busy-overlay { position: absolute; inset: 0; display: none; align-items: center; justify-content: center; background: rgba(15, 18, 23, 0.72); backdrop-filter: blur(2px); z-index: 10; padding: 20px; text-align: center; }
  .busy-overlay.visible { display: flex; }
  .busy-card { background: #1b1f27; border: 1px solid #d97706; border-radius: 10px; padding: 14px 18px; max-width: 440px; color: #fef3c7; font-size: 13px; line-height: 1.5; }
  #screen { display: block; max-width: 100%%; max-height: 100%%; border: 1px solid #2b313d; border-radius: 6px; cursor: crosshair; user-select: none; background: #000; }
</style>
</head>
<body>
<div class="bar">
  <span id="status" class="badge">Connecting...</span>
  <button id="btn-back" type="button" onclick="send({type:'go_back'})">Back</button>
  <button id="btn-reload" type="button" onclick="send({type:'reload'})">Reload</button>
  <button id="btn-release" type="button" style="display:none" onclick="send({type:'release_control'})">Release Control</button>
  <div id="rec-bar" class="rec-bar">
    <span id="rec-pill" class="rec-pill">⚪ 待机 · 已录 0 步</span>
    <button id="btn-rec-toggle" type="button" class="rec-start" onclick="toggleRec()">● 开始录制</button>
    <button id="btn-rec-reset" type="button" onclick="resetRec()">↺ 清空重录</button>
  </div>
  <span id="url" class="url"></span>
  <input id="txt" type="text" placeholder="Type text / OTP..." style="width:200px" />
  <button id="btn-send" type="button" onclick="sendText()">Send Text</button>
</div>
<div id="stage" class="stage" tabindex="0">
  <img id="screen" alt="Live view" draggable="false" />
  <div id="busy-overlay" class="busy-overlay"><div id="busy-msg" class="busy-card">浏览器正忙，请稍后再操作...</div></div>
</div>
<script>
const TOKEN = %q;
const RECORD_CONTROLS = %t;
const STREAM_URL = '/live/' + encodeURIComponent(TOKEN) + '/stream';
const INPUT_URL = '/live/' + encodeURIComponent(TOKEN) + '/input';
const REC_BASE = '/live/' + encodeURIComponent(TOKEN) + '/record/';
const img = document.getElementById('screen');
const stage = document.getElementById('stage');
const statusEl = document.getElementById('status');
const urlEl = document.getElementById('url');
const txtEl = document.getElementById('txt');
const busyOverlay = document.getElementById('busy-overlay');
const busyMsgEl = document.getElementById('busy-msg');
const btnBack = document.getElementById('btn-back');
const btnReload = document.getElementById('btn-reload');
const btnSend = document.getElementById('btn-send');
const btnRelease = document.getElementById('btn-release');
const recBar = document.getElementById('rec-bar');
const recPill = document.getElementById('rec-pill');
const btnRecToggle = document.getElementById('btn-rec-toggle');
const btnRecReset = document.getElementById('btn-rec-reset');
let isBusy = false;
let recState = { active: false, paused: true, event_count: 0 };
let lastFitW = 0, lastFitH = 0;

function fitScreen(force) {
  const nw = img.naturalWidth || 0;
  const nh = img.naturalHeight || 0;
  if (!nw || !nh) return;
  const pad = 16;
  const availW = Math.max(100, stage.clientWidth - pad);
  const availH = Math.max(100, stage.clientHeight - pad);
  const scale = Math.min(availW / nw, availH / nh);
  const nextW = Math.floor(nw * scale);
  const nextH = Math.floor(nh * scale);
  // Ignore tiny 1-6px aspect jitter between screencast & snapshot frames to keep display rock-solid.
  if (!force && lastFitW > 0 && Math.abs(nextW - lastFitW) <= 6 && Math.abs(nextH - lastFitH) <= 6) {
    return;
  }
  lastFitW = nextW;
  lastFitH = nextH;
  img.style.width = nextW + 'px';
  img.style.height = nextH + 'px';
}
img.addEventListener('load', () => fitScreen(false));
window.addEventListener('resize', () => fitScreen(true));
window.addEventListener('focus', () => {
  if (!isBusy) send({ type: 'refresh_frame' });
});

function renderRecState(st) {
  if (!RECORD_CONTROLS || !st) return;
  recState = st;
  const cnt = Number(st.event_count || 0);
  if (!st.active) {
    recPill.textContent = '录制未开启';
    recPill.classList.remove('recording');
    btnRecToggle.disabled = true;
    btnRecReset.disabled = true;
    return;
  }
  btnRecToggle.disabled = false;
  btnRecReset.disabled = false;
  if (st.paused) {
    recPill.textContent = '⚪ 待机 · 已录 ' + cnt + ' 步';
    recPill.classList.remove('recording');
    btnRecToggle.textContent = cnt > 0 ? '● 继续录制' : '● 开始录制';
    btnRecToggle.classList.remove('rec-pause');
    btnRecToggle.classList.add('rec-start');
  } else {
    recPill.textContent = '● REC · 已录 ' + cnt + ' 步';
    recPill.classList.add('recording');
    btnRecToggle.textContent = '⏸ 暂停录制';
    btnRecToggle.classList.remove('rec-start');
    btnRecToggle.classList.add('rec-pause');
  }
}

function refreshRecStatus() {
  if (!RECORD_CONTROLS) return;
  fetch(REC_BASE + 'status').then(r => r.ok ? r.json() : null).then(d => { if (d) renderRecState(d); }).catch(() => {});
}

function toggleRec() {
  if (!RECORD_CONTROLS || !recState.active) return;
  const op = recState.paused ? 'start' : 'pause';
  fetch(REC_BASE + op, { method: 'POST' }).then(r => r.ok ? r.json() : null).then(d => { if (d) renderRecState(d); }).catch(() => {});
}

function resetRec() {
  if (!RECORD_CONTROLS || !recState.active) return;
  fetch(REC_BASE + 'reset', { method: 'POST' }).then(r => r.ok ? r.json() : null).then(d => { if (d) renderRecState(d); }).catch(() => {});
}

if (RECORD_CONTROLS) {
  recBar.classList.add('visible');
  refreshRecStatus();
  setInterval(refreshRecStatus, 1500);
}

function applyLeaseStatus(st) {
  isBusy = Boolean(st && st.busy);
  btnBack.disabled = isBusy;
  btnReload.disabled = isBusy;
  btnSend.disabled = isBusy;
  txtEl.disabled = isBusy;
  if (isBusy) {
    statusEl.textContent = '浏览器正忙';
    statusEl.classList.remove('off');
    statusEl.classList.add('busy');
    busyMsgEl.textContent = (st && st.message) || '浏览器正忙，当前由其他任务执行中，完成后将自动恢复';
    busyOverlay.classList.add('visible');
    btnRelease.style.display = 'none';
  } else {
    statusEl.classList.remove('busy', 'off');
    busyOverlay.classList.remove('visible');
    if (st && st.operator_holding) {
      statusEl.textContent = '操控锁定中';
      btnRelease.style.display = '';
    } else {
      statusEl.textContent = 'Live (' + TOKEN.slice(0, 12) + ')';
      btnRelease.style.display = 'none';
    }
  }
}

function send(payload) {
  if (isBusy && payload.type !== 'release_control') return Promise.resolve();
  return fetch(INPUT_URL, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload)
  }).then(async (res) => {
    if (res.status === 409) {
      try {
        const d = await res.json();
        applyLeaseStatus({ busy: true, message: d.message });
      } catch (_) {
        applyLeaseStatus({ busy: true });
      }
    } else if (RECORD_CONTROLS) {
      setTimeout(refreshRecStatus, 180);
    }
  }).catch(() => {});
}
function sendText() {
  if (!txtEl.value) return;
  send({ type: 'insert_text', text: txtEl.value });
  txtEl.value = '';
}
txtEl.addEventListener('keydown', (e) => {
  if (e.key === 'Enter') { e.preventDefault(); sendText(); }
});
function mods(e) {
  return (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0);
}
function normCoords(e) {
  const r = img.getBoundingClientRect();
  if (!r.width || !r.height) return { nx: 0, ny: 0 };
  return {
    nx: Math.max(0, Math.min(1, (e.clientX - r.left) / r.width)),
    ny: Math.max(0, Math.min(1, (e.clientY - r.top) / r.height))
  };
}
img.addEventListener('click', (e) => {
  stage.focus();
  const c = normCoords(e);
  send({ type: 'click', nx: c.nx, ny: c.ny, button: 'left', modifiers: mods(e) });
});
img.addEventListener('contextmenu', (e) => {
  e.preventDefault();
  const c = normCoords(e);
  send({ type: 'click', nx: c.nx, ny: c.ny, button: 'right', modifiers: mods(e) });
});
img.addEventListener('wheel', (e) => {
  e.preventDefault();
  const c = normCoords(e);
  send({ type: 'wheel', nx: c.nx, ny: c.ny, delta_x: e.deltaX, delta_y: e.deltaY, modifiers: mods(e) });
}, { passive: false });
stage.addEventListener('keydown', (e) => {
  if (document.activeElement === txtEl) return;
  if (['Shift', 'Control', 'Alt', 'Meta'].includes(e.key)) return;
  e.preventDefault();
  send({ type: 'press_key', key: e.key, code: e.code, modifiers: mods(e) });
});
const es = new EventSource(STREAM_URL);
es.addEventListener('ready', (ev) => {
  statusEl.textContent = 'Live (' + %q.slice(0, 12) + ')';
  statusEl.classList.remove('off');
  try {
    const d = JSON.parse(ev.data);
    if (d.current_url) urlEl.textContent = d.current_url;
  } catch (_) {}
});
es.addEventListener('status', (ev) => {
  try {
    const st = JSON.parse(ev.data);
    applyLeaseStatus(st);
  } catch (_) {}
});
es.addEventListener('frame', (ev) => {
  try {
    const f = JSON.parse(ev.data);
    img.src = 'data:' + (f.mime || 'image/jpeg') + ';base64,' + f.data_b64;
    if (f.url) urlEl.textContent = f.url;
  } catch (_) {}
});
es.addEventListener('closed', () => {
  statusEl.textContent = 'Closed';
  statusEl.classList.add('off');
  es.close();
});
es.onerror = () => {
  statusEl.textContent = 'Disconnected';
  statusEl.classList.add('off');
};
</script>
</body>
</html>`
