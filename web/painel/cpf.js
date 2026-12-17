/* Aba "Consultas CPF": dispara /consultar com o ID da conversa e acompanha
   o resultado até o contexto ser injetado na ElevenLabs. */
(function () {
  const view = document.getElementById('view-cpf');
  const badge = document.getElementById('navCountCpf');
  if (!view) return;

  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const ETAPAS = {
    aguardando_resultado: ['Aguardando resultado', 'observe'],
    enviando_contexto: ['Enviando contexto', 'observe'],
    contexto_enviado: ['Contexto enviado', 'success'],
    falha_no_envio: ['Falha no envio', 'danger'],
    sem_resultado: ['Sem resultado no prazo', 'warn'],
    erro: ['Erro', 'danger'],
  };
  const EM_ANDAMENTO = new Set(['aguardando_resultado', 'enviando_contexto']);

  let itens = [];
  let ultimoJSON = '';
  let montado = false;

  const css = document.createElement('style');
  css.textContent = `
    .cpf-grid { display:grid; grid-template-columns: 380px minmax(0,1fr); gap:18px; align-items:start; }
    @media (max-width: 1000px) { .cpf-grid { grid-template-columns: 1fr; } }
    .cpf-list { display:flex; flex-direction:column; gap:12px; }
    .cpf-item { border:1px solid var(--border-subtle); border-radius:14px; padding:14px; background:#fff; }
    .cpf-row { display:flex; align-items:center; justify-content:space-between; gap:10px; flex-wrap:wrap; }
    .cpf-cpf { font-family:var(--font-mono); font-weight:700; font-size:14px; color:var(--navy); }
    .cpf-meta { font-size:12px; color:var(--text-secondary); margin-top:4px; word-break:break-all; }
    .cpf-pill { display:inline-flex; align-items:center; gap:6px; padding:3px 10px; border-radius:999px; font-size:11.5px; font-weight:700; }
    .cpf-pill.observe { background:var(--observe-bg); color:#0369A1; }
    .cpf-pill.success { background:var(--success-bg); color:var(--success); }
    .cpf-pill.danger { background:var(--danger-bg); color:var(--danger); }
    .cpf-pill.warn { background:var(--accent-soft); color:#B45309; }
    .cpf-pill.observe::before { content:''; width:7px; height:7px; border-radius:50%; background:currentColor; animation: cpfPulse 1.2s ease-in-out infinite; }
    @keyframes cpfPulse { 50% { opacity:.25; } }
    @media (prefers-reduced-motion: reduce) { .cpf-pill.observe::before { animation:none; } }
    .cpf-res { margin-top:10px; display:flex; align-items:center; gap:10px; flex-wrap:wrap; font-size:13px; }
    .cpf-eleg { font-weight:800; letter-spacing:.02em; padding:4px 10px; border-radius:8px; }
    .cpf-eleg.sim { background:var(--success-bg); color:var(--success); }
    .cpf-eleg.nao { background:var(--danger-bg); color:var(--danger); }
    .cpf-ctx { margin-top:10px; padding:10px 12px; border-radius:10px; background:var(--bg-canvas); font-size:12.5px; color:var(--navy); }
    .cpf-ctx small { display:block; color:var(--text-muted); font-size:11px; margin-bottom:3px; }
    .cpf-err { margin-top:8px; font-size:12.5px; color:var(--danger); }
    .cpf-item details { margin-top:8px; font-size:12px; color:var(--text-secondary); }
    .cpf-item summary { cursor:pointer; color:var(--text-muted); }
    .cpf-item ol { margin:6px 0 0; padding-left:18px; }
    .cpf-item li { margin:2px 0; }
    .cpf-item li time { font-family:var(--font-mono); color:var(--text-muted); margin-right:6px; }
    .cpf-out { margin-top:12px; font-size:12.5px; padding:10px 12px; border-radius:10px; display:none; }
    .cpf-out.ok { display:block; background:var(--success-bg); color:var(--success); }
    .cpf-out.err { display:block; background:var(--danger-bg); color:var(--danger); }
    .cpf-code { font-family:var(--font-mono); font-size:11.5px; background:var(--bg-canvas); border-radius:10px; padding:10px 12px; white-space:pre-wrap; word-break:break-all; color:var(--navy); margin:6px 0 0; }
    .cpf-empty { padding:28px; text-align:center; color:var(--text-muted); font-size:13px; }
  `;
  document.head.appendChild(css);

  function mascaraCPF(c) {
    const d = String(c || '').replace(/\D/g, '');
    return d.length === 11 ? `${d.slice(0, 3)}.${d.slice(3, 6)}.${d.slice(6, 9)}-${d.slice(9)}` : d;
  }
  function hora(iso) {
    const d = new Date(iso);
    return isNaN(d) ? '' : d.toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  }
  function conversasAtivas() {
    try { return (typeof state !== 'undefined' && Array.isArray(state.conversations)) ? state.conversations : []; } catch (_) { return []; }
  }

  function montar() {
    const origem = window.location.origin;
    view.innerHTML = `
      <div class="cpf-grid">
        <div style="display:flex; flex-direction:column; gap:16px;">
          <div class="white-card">
            <h2 class="page-title" style="font-size:17px;">Nova consulta</h2>
            <p style="margin:4px 0 16px; font-size:12.5px; color:var(--text-secondary);">Envia o cadastro ao sistema e, quando o resultado sair, injeta elegível ou inelegível na conversa.</p>
            <form id="cpfForm" autocomplete="off">
              <div class="form-field">
                <label class="form-label" for="cpfConv">Conversa da ElevenLabs *</label>
                <select class="form-input" id="cpfConvSel"></select>
                <input class="form-input" id="cpfConv" placeholder="conv_..." required style="margin-top:6px;" />
                <span class="form-help">Escolha uma chamada ao vivo ou cole o ID da conversa.</span>
              </div>
              <div class="form-field">
                <label class="form-label" for="cpfCpf">CPF *</label>
                <input class="form-input" id="cpfCpf" inputmode="numeric" placeholder="000.000.000-00" required />
              </div>
              <div class="form-field">
                <label class="form-label" for="cpfTel">Celular com DDD *</label>
                <input class="form-input" id="cpfTel" inputmode="tel" placeholder="(11) 98765-4321" required />
              </div>
              <button type="submit" class="btn-primary-orange tactile" id="cpfEnviar" style="width:100%; justify-content:center; height:40px;">Consultar e acompanhar</button>
              <span class="form-help" style="display:block; margin-top:8px;">Cria um registro real no sistema de consulta.</span>
              <div class="cpf-out" id="cpfOut"></div>
            </form>
          </div>

          <div class="white-card">
            <h3 class="inspector-section-title">Ligar no agente (tool webhook)</h3>
            <p style="margin:0; font-size:12.5px; color:var(--text-secondary);">POST em <code>${esc(origem)}/consultar</code> com header <code>X-API-Key</code> e corpo:</p>
            <pre class="cpf-code">{
  "cpf": "{{cpf}}",
  "telefone": "{{telefone}}",
  "conversation_id": "{{system__conversation_id}}"
}</pre>
            <p style="margin:8px 0 0; font-size:12px; color:var(--text-muted);">O agente precisa de <em>Monitoring</em> ativo e a chave do workspace precisa de permissão de escrita em ElevenAgents.</p>
            <a href="/logout" class="btn-ghost tactile" style="display:inline-flex; margin-top:14px; text-decoration:none;">Sair do painel</a>
          </div>
        </div>

        <div class="white-card">
          <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom:12px;">
            <h2 class="page-title" style="font-size:17px;">Acompanhamentos <span id="cpfTotal" style="color:var(--text-muted); font-weight:600;"></span></h2>
            <button class="btn-ghost tactile" id="cpfAtualizar">Atualizar</button>
          </div>
          <div class="cpf-list" id="cpfLista"><div class="cpf-empty">Carregando…</div></div>
        </div>
      </div>`;

    const sel = view.querySelector('#cpfConvSel');
    const conv = view.querySelector('#cpfConv');
    sel.addEventListener('change', () => { if (sel.value) conv.value = sel.value; });
    view.querySelector('#cpfAtualizar').addEventListener('click', () => carregar(true));
    view.querySelector('#cpfForm').addEventListener('submit', enviar);
    view.querySelector('#cpfLista').addEventListener('click', async (ev) => {
      const btn = ev.target.closest('[data-reenviar]');
      if (!btn) return;
      btn.disabled = true;
      btn.textContent = 'Enviando…';
      try {
        await fetch(`/api/acompanhamentos/${encodeURIComponent(btn.dataset.reenviar)}/reenviar`, { method: 'POST' });
      } finally {
        carregar(true);
      }
    });
    montado = true;
  }

  function atualizarSelect() {
    const sel = view.querySelector('#cpfConvSel');
    if (!sel) return;
    const atual = sel.value;
    const convs = conversasAtivas();
    const chave = convs.map((c) => c.conversationId).join(',');
    if (sel.dataset.chave === chave && sel.options.length) return; // não fecha o select aberto à toa
    sel.dataset.chave = chave;
    sel.innerHTML = `<option value="">${convs.length ? `Chamadas ao vivo (${convs.length})` : 'Nenhuma chamada ao vivo agora'}</option>` +
      convs.map((c) => {
        const rot = [c.workspaceName, c.agentName || c.agentId, c.callerNumber].filter(Boolean).join(' · ');
        return `<option value="${esc(c.conversationId)}" data-ws="${esc(c.workspaceId)}">${esc(rot)} — ${esc(c.conversationId)}</option>`;
      }).join('');
    if (convs.some((c) => c.conversationId === atual)) sel.value = atual;
  }

  async function enviar(ev) {
    ev.preventDefault();
    const out = view.querySelector('#cpfOut');
    const btn = view.querySelector('#cpfEnviar');
    const convID = view.querySelector('#cpfConv').value.trim();
    const opt = view.querySelector(`#cpfConvSel option[value="${CSS.escape(convID)}"]`);
    const corpo = {
      cpf: view.querySelector('#cpfCpf').value,
      telefone: view.querySelector('#cpfTel').value,
      conversation_id: convID,
    };
    if (opt && opt.dataset.ws && !opt.dataset.ws.startsWith('ws_mock_')) corpo.workspace_id = opt.dataset.ws;

    btn.disabled = true;
    btn.textContent = 'Consultando…';
    out.className = 'cpf-out';
    try {
      const r = await fetch('/consultar', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(corpo) });
      const j = await r.json().catch(() => ({}));
      if (r.ok && j.enviado) {
        out.className = 'cpf-out ok';
        out.textContent = 'Cadastro enviado. Acompanhando o resultado.';
        view.querySelector('#cpfCpf').value = '';
        view.querySelector('#cpfTel').value = '';
      } else {
        out.className = 'cpf-out err';
        out.textContent = j.erro || `Falha (${r.status}).`;
      }
    } catch (e) {
      out.className = 'cpf-out err';
      out.textContent = 'Sem resposta do servidor: ' + e.message;
    } finally {
      btn.disabled = false;
      btn.textContent = 'Consultar e acompanhar';
      carregar(true);
    }
  }

  function itemHTML(a) {
    const [rot, tom] = ETAPAS[a.etapa] || [a.etapa, 'observe'];
    const r = a.resultado;
    const res = r ? `
      <div class="cpf-res">
        <span class="cpf-eleg ${r.elegivel ? 'sim' : 'nao'}">${r.elegivel ? 'ELEGÍVEL' : 'INELEGÍVEL'}</span>
        ${r.score ? `<span>Score <strong>${esc(r.score)}</strong></span>` : ''}
        ${!r.elegivel && r.observacao ? `<span style="color:var(--text-secondary);">${esc(r.observacao)}</span>` : ''}
      </div>` : '';
    const ctx = a.contexto ? `
      <div class="cpf-ctx"><small>Contexto ${a.etapa === 'contexto_enviado' ? 'enviado à conversa' : 'a enviar'}</small>${esc(a.contexto)}</div>` : '';
    const podeReenviar = a.contexto && !EM_ANDAMENTO.has(a.etapa);
    return `
      <div class="cpf-item" data-id="${esc(a.id)}">
        <div class="cpf-row">
          <span class="cpf-cpf">${esc(mascaraCPF(a.cpf))}</span>
          <span class="cpf-pill ${tom}">${esc(rot)}</span>
        </div>
        <div class="cpf-meta">Conversa <code>${esc(a.conversation_id)}</code>${a.callback_url ? ' · retorno por callback' : ''}${a.workspace ? ` · ${esc(a.workspace)}` : ''} · início ${esc(hora(a.criado_em))}</div>
        ${res}${ctx}
        ${a.erro ? `<div class="cpf-err">${esc(a.erro)}</div>` : ''}
        <div class="cpf-row" style="margin-top:6px;">
          <details><summary>Linha do tempo (${(a.eventos || []).length})</summary>
            <ol>${(a.eventos || []).map((e) => `<li><time>${esc(hora(e.em))}</time>${esc(e.texto)}</li>`).join('')}</ol>
          </details>
          ${podeReenviar ? `<button class="btn-ghost tactile" data-reenviar="${esc(a.id)}">Reenviar contexto</button>` : ''}
        </div>
      </div>`;
  }

  function desenharLista() {
    const lista = view.querySelector('#cpfLista');
    if (!lista) return;
    view.querySelector('#cpfTotal').textContent = itens.length ? `(${itens.length})` : '';
    lista.innerHTML = itens.length ? itens.map(itemHTML).join('') : '<div class="cpf-empty">Nenhuma consulta acompanhada ainda.</div>';
  }

  function atualizarBadge() {
    const n = itens.filter((a) => EM_ANDAMENTO.has(a.etapa)).length;
    badge.textContent = String(n);
    badge.classList.toggle('is-zero', n === 0);
    badge.classList.toggle('is-accent', n > 0);
  }

  const visivel = () => view.classList.contains('is-visible');

  async function carregar(forcar) {
    try {
      const r = await fetch('/api/acompanhamentos', { cache: 'no-store' });
      if (r.status === 401) { window.location.href = '/login'; return; }
      if (!r.ok) return;
      const texto = await r.text();
      if (texto === ultimoJSON && !forcar) return;
      ultimoJSON = texto;
      itens = (JSON.parse(texto).acompanhamentos) || [];
      atualizarBadge();
      if (visivel()) {
        // Mantém abertas as linhas do tempo que estavam abertas.
        const abertos = new Set([...view.querySelectorAll('.cpf-item details[open]')].map((d) => d.closest('.cpf-item').dataset.id));
        desenharLista();
        view.querySelectorAll('.cpf-item').forEach((el) => { if (abertos.has(el.dataset.id)) el.querySelector('details').open = true; });
      }
    } catch (_) { /* tenta de novo no próximo ciclo */ }
  }

  function render() {
    if (!montado) montar();
    atualizarSelect();
    desenharLista();
    carregar(true);
  }

  (function ciclo() {
    carregar(false).finally(() => {
      if (visivel()) atualizarSelect();
      setTimeout(ciclo, visivel() ? 3000 : 10000);
    });
  })();

  window.painelCPF = { render };
})();
