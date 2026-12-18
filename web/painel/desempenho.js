/* Aba "Desempenho": CPFs consultados, digitados, aprovados e reprovados
   por dia, semana ou mês (GET /api/desempenho). */
(function () {
  const view = document.getElementById('view-desempenho');
  if (!view) return;

  // Azul e laranja passam no teste de daltonismo; verde e vermelho não passam.
  const SERIES = [
    ['aprovados', 'Aprovados'],
    ['reprovados', 'Reprovados'],
    ['sem_resultado', 'Sem resultado'],
  ];
  const ANTERIOR = { dia: 'Dia anterior', semana: 'Semana anterior', mes: 'Mês anterior' };

  let periodo = 'semana';
  let data = hoje();
  let pedido = 0;
  let montado = false;

  const css = document.createElement('style');
  css.textContent = `
    .dsp { --dsp-aprovados:#257DE0; --dsp-reprovados:#F47230; --dsp-sem_resultado:#B4BECC; display:flex; flex-direction:column; gap:18px; }
    .dsp-filtros { display:flex; align-items:center; gap:10px 14px; flex-wrap:wrap; }
    .dsp-seg { display:inline-flex; padding:3px; border-radius:12px; background:rgba(20,43,74,.07); }
    .dsp-seg button { border:0; background:none; min-width:76px; height:34px; border-radius:9px; font-size:13.5px; font-weight:600; color:var(--text-secondary); cursor:pointer; }
    .dsp-seg button[aria-pressed="true"] { background:#fff; color:var(--navy); box-shadow:0 1px 3px rgba(20,43,74,.16); }
    .dsp-nav { display:inline-flex; align-items:center; gap:4px; }
    .dsp-seta { width:34px; height:34px; border:0; border-radius:10px; background:none; color:var(--navy); cursor:pointer; display:grid; place-items:center; }
    .dsp-seta:hover:not(:disabled) { background:rgba(20,43,74,.07); }
    .dsp-seta:disabled { opacity:.25; cursor:default; }
    .dsp-rotulo { min-width:210px; text-align:center; font-size:15px; font-weight:650; color:var(--navy); }
    .dsp-filtros button:focus-visible, .dsp-col:focus-visible, .dsp summary:focus-visible { outline:2px solid var(--navy); outline-offset:2px; }
    .dsp-corpo { display:flex; flex-direction:column; gap:18px; transition:opacity .15s; }
    .dsp-corpo.carregando { opacity:.5; }
    .dsp-painel { background:#fff; border:1px solid var(--border-subtle); border-radius:var(--radius-card); padding:26px 28px; }
    .dsp-numeros { display:grid; grid-template-columns:minmax(210px,1.5fr) repeat(3,minmax(120px,1fr)); align-items:end; gap:22px 0; }
    .dsp-num { padding-left:24px; border-left:1px solid var(--border-strong); }
    .dsp-num.hero { padding-left:0; border-left:0; }
    .dsp-num dt { font-size:13.5px; font-weight:600; color:var(--text-secondary); display:flex; align-items:center; gap:7px; }
    .dsp-num dd { margin:0; color:var(--navy); }
    .dsp-valor { font-size:32px; font-weight:680; line-height:1.15; letter-spacing:-.02em; margin-top:4px; }
    .hero .dsp-valor { font-size:68px; line-height:1; letter-spacing:-.04em; }
    .dsp-nota { font-size:12.5px; color:var(--text-secondary); margin-top:5px; min-height:18px; }
    .dsp-chave { width:10px; height:10px; border-radius:3px; flex:none; }
    .dsp-barra { display:flex; gap:2px; height:28px; margin-top:26px; }
    .dsp-barra > div { border-radius:4px; min-width:3px; display:flex; align-items:center; padding-left:10px; font-size:12.5px; font-weight:650; color:#fff; white-space:nowrap; transition:flex-grow .35s cubic-bezier(.2,.8,.2,1); }
    .dsp-barra > div.escuro { color:#0B0B0B; }
    .dsp-titulo { margin:0; font-size:16px; font-weight:680; color:var(--navy); }
    .dsp-cab { display:flex; justify-content:space-between; align-items:center; gap:10px 20px; flex-wrap:wrap; margin-bottom:22px; }
    .dsp-legenda { display:flex; gap:16px; flex-wrap:wrap; font-size:12.5px; color:var(--text-secondary); }
    .dsp-legenda span { display:inline-flex; align-items:center; gap:6px; }
    .dsp-graf { position:relative; display:grid; grid-template-columns:34px minmax(0,1fr); margin-top:38px; }
    .dsp-eixo { position:relative; height:240px; }
    .dsp-eixo span { position:absolute; right:10px; transform:translateY(50%); font-size:11.5px; font-variant-numeric:tabular-nums; color:var(--text-secondary); }
    .dsp-area { position:relative; height:240px; }
    .dsp-grade { position:absolute; left:0; right:0; height:1px; background:#E6EAF0; }
    .dsp-grade.base { background:#BBC5D2; }
    .dsp-cols { position:absolute; inset:0; display:flex; }
    .dsp-col { flex:1 1 0; min-width:0; display:flex; flex-direction:column; justify-content:flex-end; align-items:center; border-radius:6px; }
    .dsp-col:hover, .dsp-col:focus-visible { background:rgba(20,43,74,.05); }
    .dsp-pilha { width:min(24px,72%); display:flex; flex-direction:column-reverse; gap:2px; }
    .dsp-pilha i { display:block; min-height:2px; }
    .dsp-pilha i:last-child { border-radius:4px 4px 0 0; }
    .dsp-topo { font-size:12px; font-weight:650; color:var(--navy); margin-bottom:5px; }
    .dsp-x { grid-column:2; display:flex; margin-top:9px; }
    .dsp-x span { flex:1 1 0; min-width:0; text-align:center; font-size:11.5px; color:var(--text-secondary); white-space:nowrap; overflow:visible; }
    .dsp-x .hoje { color:var(--navy); font-weight:700; }
    .dsp-dica { position:absolute; z-index:5; pointer-events:none; background:#fff; border:1px solid var(--border-strong); border-radius:11px; box-shadow:0 10px 28px rgba(20,43,74,.16); padding:10px 13px; font-size:12.5px; color:var(--text-secondary); min-width:168px; }
    .dsp-dica strong { color:var(--navy); font-size:13.5px; display:inline-block; min-width:22px; }
    .dsp-dica div { display:flex; align-items:center; gap:7px; margin-top:4px; }
    .dsp-dica i { width:12px; height:3px; border-radius:2px; flex:none; }
    .dsp-vazio { text-align:center; padding:54px 20px; color:var(--text-secondary); font-size:14px; }
    .dsp-vazio strong { display:block; color:var(--navy); font-size:16px; margin-bottom:5px; }
    .dsp details { font-size:13px; color:var(--text-secondary); }
    .dsp summary { cursor:pointer; font-weight:600; color:var(--navy); width:max-content; border-radius:4px; }
    .dsp-rolagem { overflow-x:auto; margin-top:12px; }
    .dsp table { border-collapse:collapse; width:100%; font-variant-numeric:tabular-nums; }
    .dsp th, .dsp td { text-align:right; padding:7px 12px; border-bottom:1px solid var(--border-subtle); white-space:nowrap; }
    .dsp th:first-child, .dsp td:first-child { text-align:left; padding-left:0; }
    .dsp thead th { font-weight:600; }
    .dsp tbody th { font-weight:500; color:var(--navy); }
    .dsp-explica { max-width:74ch; margin:14px 0 0; font-size:13px; color:var(--text-secondary); line-height:1.55; }
    @media (max-width:760px) {
      .dsp-painel { padding:20px 18px; }
      .dsp-numeros { grid-template-columns:repeat(3,minmax(0,1fr)); align-items:start; }
      .dsp-num.hero { grid-column:1 / -1; }
      .dsp-num { padding-left:12px; }
      .dsp-num:nth-child(2) { padding-left:0; border-left:0; }
      .dsp-num dt { font-size:12.5px; }
      .dsp-valor { font-size:26px; }
      .dsp-rotulo { min-width:0; flex:1; }
      .dsp-nav { width:100%; }
    }
    @media (prefers-reduced-motion: reduce) { .dsp * { transition:none !important; } }
  `;
  document.head.appendChild(css);

  /* ---------- datas (sempre AAAA-MM-DD, sem fuso) ---------- */
  function hoje() {
    return new Intl.DateTimeFormat('en-CA', { timeZone: 'America/Sao_Paulo', year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date());
  }
  const paraData = (s) => new Date(s.slice(0, 10) + 'T00:00:00Z');
  const fmt = (s, opcoes) => paraData(s).toLocaleDateString('pt-BR', { timeZone: 'UTC', ...opcoes });
  function mover(s, passos) {
    const d = paraData(s);
    if (periodo === 'mes') { d.setUTCDate(1); d.setUTCMonth(d.getUTCMonth() + passos); }
    else d.setUTCDate(d.getUTCDate() + passos * (periodo === 'semana' ? 7 : 1));
    return d.toISOString().slice(0, 10);
  }
  function inicioDoPeriodo(s) {
    const d = paraData(s);
    if (periodo === 'mes') d.setUTCDate(1);
    if (periodo === 'semana') d.setUTCDate(d.getUTCDate() - ((d.getUTCDay() + 6) % 7));
    return d.toISOString().slice(0, 10);
  }
  function rotuloPeriodo() {
    const ini = inicioDoPeriodo(data);
    if (periodo === 'dia') return (ini === hoje() ? 'Hoje, ' : '') + fmt(ini, { day: 'numeric', month: 'long', year: 'numeric' });
    if (periodo === 'mes') {
      const t = fmt(ini, { month: 'long', year: 'numeric' });
      return t[0].toUpperCase() + t.slice(1);
    }
    const f = paraData(ini);
    f.setUTCDate(f.getUTCDate() + 6);
    const fim = f.toISOString().slice(0, 10);
    const mesmoMes = ini.slice(0, 7) === fim.slice(0, 7);
    return `${fmt(ini, mesmoMes ? { day: 'numeric' } : { day: 'numeric', month: 'short' })} a ${fmt(fim, { day: 'numeric', month: mesmoMes ? 'long' : 'short', year: 'numeric' })}`;
  }

  /* ---------- DOM ---------- */
  function el(tag, classe, texto) {
    const n = document.createElement(tag);
    if (classe) n.className = classe;
    if (texto !== undefined) n.textContent = texto;
    return n;
  }
  const cor = (serie) => `var(--dsp-${serie})`;
  const num = (n) => Number(n).toLocaleString('pt-BR');
  const pct = (parte, todo) => Math.round((parte / todo) * 100) + '%';

  function montar() {
    view.innerHTML = `
      <div class="dsp">
        <div class="dsp-filtros">
          <div class="dsp-seg" role="group" aria-label="Período">
            <button type="button" data-p="dia">Dia</button>
            <button type="button" data-p="semana">Semana</button>
            <button type="button" data-p="mes">Mês</button>
          </div>
          <div class="dsp-nav">
            <button type="button" class="dsp-seta" data-passo="-1" aria-label="Período anterior"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><polyline points="15 6 9 12 15 18"></polyline></svg></button>
            <div class="dsp-rotulo" aria-live="polite"></div>
            <button type="button" class="dsp-seta" data-passo="1" aria-label="Próximo período"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><polyline points="9 6 15 12 9 18"></polyline></svg></button>
          </div>
          <button type="button" class="btn-ghost tactile" data-hoje>Ir para hoje</button>
        </div>
        <div class="dsp-corpo"></div>
      </div>`;
    view.querySelectorAll('[data-p]').forEach((b) => b.addEventListener('click', () => { periodo = b.dataset.p; carregar(); }));
    view.querySelectorAll('[data-passo]').forEach((b) => b.addEventListener('click', () => {
      const nova = mover(data, Number(b.dataset.passo));
      data = nova > hoje() ? hoje() : nova;
      carregar();
    }));
    view.querySelector('[data-hoje]').addEventListener('click', () => { data = hoje(); carregar(); });
    montado = true;
  }

  function atualizarFiltros() {
    view.querySelectorAll('[data-p]').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.p === periodo)));
    view.querySelector('.dsp-rotulo').textContent = rotuloPeriodo();
    const atual = inicioDoPeriodo(data) === inicioDoPeriodo(hoje());
    view.querySelector('[data-passo="1"]').disabled = atual;
    view.querySelector('[data-hoje]').style.display = atual ? 'none' : '';
  }

  async function buscar(dia) {
    const r = await fetch(`/api/desempenho?periodo=${periodo}&data=${dia}`, { cache: 'no-store' });
    if (r.status === 401) { window.location.href = '/login'; throw new Error('sessão encerrada'); }
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.erro || `o servidor respondeu ${r.status}`);
    return j;
  }

  async function carregar() {
    const meu = ++pedido;
    atualizarFiltros();
    const corpo = view.querySelector('.dsp-corpo');
    corpo.classList.add('carregando');
    try {
      const [agora, antes] = await Promise.all([buscar(data), buscar(mover(data, -1))]);
      if (meu !== pedido) return;
      desenhar(corpo, agora, antes);
    } catch (e) {
      if (meu !== pedido) return;
      const p = el('div', 'dsp-painel dsp-vazio');
      p.append(el('strong', '', 'Não foi possível carregar os números'), el('span', '', e.message));
      corpo.replaceChildren(p);
    }
    corpo.classList.remove('carregando');
  }

  function desenhar(corpo, d, antes) {
    // Mantém a tabela aberta e o foco ao atualizar sozinho.
    const aberta = !!corpo.querySelector('details[open]');
    const focada = [...corpo.querySelectorAll('.dsp-col')].indexOf(document.activeElement);
    corpo.replaceChildren(resumo(d, antes), grafico(d), tabela(d, aberta));
    if (focada >= 0) corpo.querySelectorAll('.dsp-col')[focada]?.focus({ preventScroll: true });
  }

  function numero(titulo, valor, nota, serie, hero) {
    const n = el('div', 'dsp-num' + (hero ? ' hero' : ''));
    const dt = el('dt');
    if (serie) { const k = el('span', 'dsp-chave'); k.style.background = cor(serie); dt.append(k); }
    dt.append(titulo);
    const dd = el('dd');
    dd.append(el('div', 'dsp-valor', num(valor)), el('div', 'dsp-nota', nota));
    n.append(dt, dd);
    return n;
  }

  function resumo(d, antes) {
    const t = d.total;
    const comResultado = t.aprovados + t.reprovados;
    const p = el('section', 'dsp-painel');
    p.setAttribute('aria-label', 'Totais do período');
    const dl = el('dl', 'dsp-numeros');
    dl.style.margin = '0';
    dl.append(
      numero('CPFs consultados', t.consultados, `${ANTERIOR[periodo]}: ${num(antes.total.consultados)}`, null, true),
      numero('Digitados', t.digitados, 'enviados ao sistema'),
      numero('Aprovados', t.aprovados, comResultado ? `${pct(t.aprovados, comResultado)} dos analisados` : '', 'aprovados'),
      numero('Reprovados', t.reprovados, comResultado ? `${pct(t.reprovados, comResultado)} dos analisados` : '', 'reprovados'),
    );
    p.append(dl);
    if (t.consultados) {
      const barra = el('div', 'dsp-barra');
      barra.setAttribute('role', 'img');
      barra.setAttribute('aria-label', SERIES.map(([k, nome]) => `${nome}: ${num(t[k])} (${pct(t[k], t.consultados)})`).join(', '));
      for (const [k, nome] of SERIES) {
        if (!t[k]) continue;
        const parte = t[k] / t.consultados;
        const b = el('div', k === 'sem_resultado' ? 'escuro' : '', parte >= 0.1 ? pct(t[k], t.consultados) : '');
        b.style.flex = `${t[k]} 1 0`;
        b.style.background = cor(k);
        b.title = `${nome}: ${num(t[k])} (${pct(t[k], t.consultados)} dos consultados)`;
        barra.append(b);
      }
      p.append(barra);
    }
    return p;
  }

  function rotuloPonto(p, longo) {
    const h = Number(p.em.slice(11, 13));
    if (periodo === 'dia') return longo ? `${h}h às ${h + 1}h` : `${h}h`;
    if (longo) return fmt(p.em, { weekday: 'long', day: 'numeric', month: 'long' });
    if (periodo === 'semana') return fmt(p.em, { weekday: 'short' }).replace('.', '') + ' ' + Number(p.em.slice(8, 10));
    return String(Number(p.em.slice(8, 10)));
  }

  function escala(max) {
    const bruto = Math.max(max, 4) / 4;
    const base = 10 ** Math.floor(Math.log10(bruto));
    const passo = Math.max(1, [1, 2, 5, 10].map((m) => m * base).find((v) => v >= bruto));
    return { passo, topo: Math.ceil(Math.max(max, 4) / passo) * passo };
  }

  function grafico(d) {
    const p = el('section', 'dsp-painel');
    const cab = el('div', 'dsp-cab');
    const leg = el('div', 'dsp-legenda');
    for (const [k, nome] of SERIES) {
      const s = el('span');
      const q = el('i', 'dsp-chave');
      q.style.background = cor(k);
      s.append(q, nome);
      leg.append(s);
    }
    cab.append(el('h2', 'dsp-titulo', periodo === 'dia' ? 'CPFs por hora' : 'CPFs por dia'), leg);
    p.append(cab);

    if (!d.total.consultados) {
      const v = el('div', 'dsp-vazio');
      v.append(el('strong', '', 'Nenhum CPF consultado neste período'), el('span', '', 'Use as setas acima para ver outra data.'));
      p.append(v);
      return p;
    }

    const max = Math.max(...d.pontos.map((x) => x.consultados));
    const { passo, topo } = escala(max);
    const graf = el('div', 'dsp-graf');
    const eixo = el('div', 'dsp-eixo');
    const area = el('div', 'dsp-area');
    for (let v = 0; v <= topo; v += passo) {
      const s = el('span', '', num(v));
      s.style.bottom = (v / topo) * 100 + '%';
      const g = el('div', 'dsp-grade' + (v ? '' : ' base'));
      g.style.bottom = (v / topo) * 100 + '%';
      eixo.append(s);
      area.append(g);
    }
    const cols = el('div', 'dsp-cols');
    const x = el('div', 'dsp-x');
    const dica = el('div', 'dsp-dica');
    dica.hidden = true;
    const pula = periodo === 'dia' ? 3 : periodo === 'mes' ? (window.innerWidth < 760 ? 5 : 2) : 1;
    const agora = hoje();
    let marcouPico = false;

    d.pontos.forEach((pt, i) => {
      const c = el('div', 'dsp-col');
      c.tabIndex = 0;
      c.setAttribute('role', 'img');
      c.setAttribute('aria-label', `${rotuloPonto(pt, true)}: ${num(pt.consultados)} consultados, ${num(pt.digitados)} digitados, ${num(pt.aprovados)} aprovados, ${num(pt.reprovados)} reprovados, ${num(pt.sem_resultado)} sem resultado`);
      if (pt.consultados === max && !marcouPico) { // só o pico leva número; o resto está na dica e na tabela
        marcouPico = true;
        c.append(el('div', 'dsp-topo', num(max)));
      }
      const pilha = el('div', 'dsp-pilha');
      const presentes = SERIES.filter(([k]) => pt[k]);
      for (const [k] of presentes) {
        const s = el('i');
        // Desconta os vãos de 2px, para o topo da coluna bater com o eixo.
        const util = (pt.consultados / topo) * 240 - 2 * (presentes.length - 1);
        s.style.height = (pt[k] / pt.consultados) * util + 'px';
        s.style.background = cor(k);
        pilha.append(s);
      }
      c.append(pilha);
      const mostrar = () => {
        dica.replaceChildren(el('span', '', rotuloPonto(pt, true)));
        const linha = (valor, nome, serie) => {
          const l = el('div');
          if (serie) { const q = el('i'); q.style.background = cor(serie); l.append(q); }
          l.append(el('strong', '', num(valor)), el('span', '', nome));
          dica.append(l);
        };
        linha(pt.consultados, 'consultados');
        linha(pt.digitados, 'digitados');
        for (const [k, nome] of SERIES) linha(pt[k], nome.toLowerCase(), k);
        dica.hidden = false;
        const meio = c.offsetLeft + c.offsetWidth / 2;
        const esq = meio + 16 + dica.offsetWidth > area.offsetWidth ? meio - dica.offsetWidth - 16 : meio + 16;
        dica.style.left = Math.max(0, esq) + 'px';
        dica.style.top = '0px';
      };
      const esconder = () => { dica.hidden = true; };
      c.addEventListener('pointerenter', mostrar);
      c.addEventListener('pointerleave', esconder);
      c.addEventListener('focus', mostrar);
      c.addEventListener('blur', esconder);
      cols.append(c);
      x.append(el('span', periodo !== 'dia' && pt.em.slice(0, 10) === agora ? 'hoje' : '', i % pula ? '' : rotuloPonto(pt)));
    });
    area.append(cols, dica);
    graf.append(eixo, area, x);
    p.append(graf);
    return p;
  }

  function tabela(d, aberta) {
    const p = el('section', 'dsp-painel');
    const det = el('details');
    det.open = aberta;
    det.append(el('summary', '', 'Ver os números em tabela'));
    const campos = ['consultados', 'digitados', 'aprovados', 'reprovados', 'sem_resultado'];
    const t = el('table');
    const th = t.createTHead().insertRow();
    for (const nome of [periodo === 'dia' ? 'Hora' : 'Dia', 'Consultados', 'Digitados', 'Aprovados', 'Reprovados', 'Sem resultado']) {
      const c = el('th', '', nome);
      c.scope = 'col';
      th.append(c);
    }
    const tb = t.createTBody();
    for (const pt of d.pontos.filter((x) => x.consultados)) {
      const l = tb.insertRow();
      const c = el('th', '', rotuloPonto(pt, true));
      c.scope = 'row';
      l.append(c);
      for (const k of campos) l.append(el('td', '', num(pt[k])));
    }
    const rol = el('div', 'dsp-rolagem');
    rol.append(t);
    det.append(rol);
    p.append(det);

    let texto = 'Cada CPF conta uma vez no período, na data da primeira consulta. Digitado é o CPF cujo cadastro foi enviado ao sistema; quando a resposta já estava guardada, ele não é digitado de novo. Sem resultado é a análise que ainda não terminou ou falhou.';
    if (d.desde) {
      const desde = new Date(d.desde);
      const dia = new Intl.DateTimeFormat('en-CA', { timeZone: 'America/Sao_Paulo', year: 'numeric', month: '2-digit', day: '2-digit' }).format(desde);
      texto += ` As consultas são gravadas desde ${fmt(dia, { day: 'numeric', month: 'long', year: 'numeric' })}; antes disso não há dados.`;
    }
    p.append(el('p', 'dsp-explica', texto));
    return p;
  }

  function render() {
    if (!montado) montar();
    carregar();
  }

  setInterval(() => {
    if (montado && view.classList.contains('is-visible') && !document.hidden && inicioDoPeriodo(data) === inicioDoPeriodo(hoje())) carregar();
  }, 60000);

  window.painelDesempenho = { render };
})();
