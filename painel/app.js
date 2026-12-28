'use strict'
const $ = s => document.querySelector(s)
let dados = null, tecnicos = [], eu = {}, relogio = 0

// Cria elementos sempre com texto puro: nada vindo do SGP é interpretado como HTML.
function el(tag, props = {}, ...filhos) {
  const e = Object.assign(document.createElement(tag), props)
  e.append(...filhos)
  return e
}
const nome = t => t.nome || t.username
const hora = s => new Date(s).toLocaleString('pt-BR', { dateStyle: 'short', timeStyle: 'medium' })
const ordenar = l => [...l].sort((a, b) => nome(a).localeCompare(nome(b), 'pt-BR'))

function avisar(texto, tipo = 'ruim') {
  const m = $('#mensagem')
  m.textContent = texto
  m.className = tipo
  m.hidden = !texto
}

async function api(metodo, caminho, corpo) {
  let r
  try {
    r = await fetch('api/' + caminho, { method: metodo, headers: { 'Content-Type': 'application/json' }, body: corpo && JSON.stringify(corpo) })
  } catch { throw new Error('Sem conexão com este sistema.') }
  const j = await r.json().catch(() => ({}))
  if (r.status === 401) { mostrarEntrada('entrar') }
  if (!r.ok) throw new Error(j.erro || 'Erro ' + r.status)
  return j
}

function mostrarEntrada(id) {
  clearInterval(relogio)
  for (const x of ['instalar', 'entrar', 'painel']) $('#' + x).hidden = x !== id
  $('#conta').hidden = id !== 'painel'
}

// Executa a ação com o botão travado e mostra o erro, se houver.
async function fazer(botao, f, ok) {
  avisar('')
  if (botao) botao.disabled = true
  try { await f(); if (ok) avisar(ok, 'bom') } catch (e) { avisar(e.message) } finally { if (botao) botao.disabled = false }
}

function aoEnviar(id, f) {
  const form = $(id)
  form.addEventListener('submit', ev => {
    ev.preventDefault()
    fazer(ev.submitter, () => f(form))
  })
}

async function iniciar() {
  eu = await api('GET', 'estado')
  if (!eu.configurado) return mostrarEntrada('instalar')
  if (!eu.usuario) return mostrarEntrada('entrar')
  mostrarEntrada('painel')
  $('#quem').textContent = eu.usuario
  document.querySelectorAll('.admin').forEach(b => { b.hidden = !eu.admin })
  aba('regras')
  await atualizar()
  if (eu.admin) preencherConfig()
  clearInterval(relogio)
  relogio = setInterval(() => { if (!document.hidden) atualizar().catch(e => avisar(e.message)) }, 10000)
  await carregarTecnicos()
}

async function carregarTecnicos() {
  tecnicos = ordenar(await api('GET', 'tecnicos'))
  limparRegra()
}

async function atualizar() {
  dados = await api('GET', 'painel')
  const s = dados.situacao, caixa = $('#situacao')
  let tipo = 'bom', titulo = 'Funcionando'
  if (s.erro) { tipo = 'ruim'; titulo = 'Falha na consulta ao SGP' }
  else if (!s.consultado) { tipo = 'atencao'; titulo = 'Fazendo a primeira consulta…' }
  else if (!dados.aplicar) { tipo = 'atencao'; titulo = 'Simulação: nada é alterado no SGP' }
  caixa.className = 'situacao ' + tipo
  $('#titulo').textContent = titulo
  $('#detalhe').textContent = s.erro ? s.erro + ' Última tentativa: ' + hora(s.ultima)
    : s.consultado ? `${s.abertas} OS não encerradas. Última consulta: ${hora(s.ultima)}. ${textoPeriodo(dados.de, dados.ate)}` : ''
  const avisos = [...(s.avisos || [])]
  if (dados.ate && dados.ate < iso(new Date())) avisos.unshift('O período escolhido já terminou. OS agendadas para depois dele não recebem auxiliares.')
  $('#avisos').replaceChildren(...avisos.map(a => el('li', {}, a)))

  listar('#lista-regras', dados.regras, 'Nenhuma regra ainda. Crie a primeira acima.', r => [
    el('div', {}, el('strong', {}, nome(r.responsavel)), el('div', { className: 'fraco' }, 'Auxiliares: ' + r.auxiliares.map(nome).join(', '))),
    el('div', { className: 'linha' },
      el('button', { className: 'leve', onclick: () => editarRegra(r) }, 'Editar'),
      el('button', { className: 'leve', onclick: ev => excluir(ev.target, 'a regra de ' + nome(r.responsavel), 'regras/' + encodeURIComponent(r.responsavel.id)) }, 'Excluir'))])

  $('#previsao').hidden = dados.aplicar || !s.consultado
  $('#previsao h2').textContent = `O que seria alterado (${s.previstas} OS)`
  listar('#lista-previsao', s.previsoes, 'Nenhuma OS seria alterada agora.', p => [
    el('div', {}, el('strong', {}, 'OS ' + p.os + ' – ' + p.responsavel), el('div', { className: 'fraco' }, p.dia ? 'Agendada para ' + dataBR(p.dia) : 'Sem agendamento'), el('div', { className: 'fraco' }, 'Receberia: ' + p.auxiliares.join(', ')))])

  $('#esgotadas').hidden = !dados.esgotadas
  $('#esgotadas p').textContent = `${dados.esgotadas} OS não puderam ser alteradas depois de várias tentativas.`
  listar('#lista-historico', dados.historico, 'Nenhuma OS alterada ainda.', h => [
    el('div', {}, el('strong', {}, 'OS ' + h.os + ' – ' + h.responsavel),
      el('div', { className: h.erro ? 'erro' : 'fraco' }, h.erro ? 'Falhou: ' + h.erro : 'Auxiliares adicionados: ' + h.auxiliares.join(', '))),
    el('span', { className: 'fraco' }, hora(h.quando))])

  $('#pedidos').hidden = !(dados.pedidos || []).length
  listar('#lista-pedidos', dados.pedidos, '', u => [
    el('div', {}, el('strong', {}, u), el('div', { className: 'fraco' }, 'Usuário e senha confirmados no SGP')),
    el('div', { className: 'linha' },
      el('button', { onclick: ev => fazer(ev.target, async () => { await api('PUT', 'usuarios', { usuario: u, admin: false }); await atualizar() }, 'Acesso liberado.') }, 'Liberar'),
      el('button', { className: 'leve', onclick: ev => fazer(ev.target, async () => { await api('DELETE', 'pedidos/' + encodeURIComponent(u)); await atualizar() }) }, 'Recusar'))])

  if (dados.usuarios) listar('#lista-usuarios', dados.usuarios, '', u => [
    el('div', {}, el('strong', {}, u.usuario), el('div', { className: 'fraco' }, u.admin ? 'Administrador' : 'Usuário')),
    el('button', { className: 'leve', onclick: ev => excluir(ev.target, 'o acesso de ' + u.usuario, 'usuarios/' + encodeURIComponent(u.usuario)) }, 'Retirar acesso')])
}

// Só redesenha se mudou, para não tirar o foco do teclado a cada atualização.
const desenhado = {}
function listar(id, itens, vazio, f) {
  const chave = JSON.stringify(itens || [])
  if (desenhado[id] === chave) return
  desenhado[id] = chave
  $(id).replaceChildren(...(itens && itens.length ? itens.map(i => el('li', {}, ...f(i))) : [el('li', { className: 'fraco' }, vazio)]))
}

function excluir(botao, oque, caminho) {
  if (!confirm(`Excluir ${oque}?`)) return
  fazer(botao, async () => { await api('DELETE', caminho); await atualizar() })
}

function aba(qual) {
  document.querySelectorAll('nav button').forEach(b => {
    const ativa = b.dataset.aba === qual
    ativa ? b.setAttribute('aria-current', 'page') : b.removeAttribute('aria-current')
    $('#aba-' + b.dataset.aba).hidden = !ativa
  })
}

// ---- regra
function limparRegra() {
  const f = $('#regra')
  $('#regra-titulo').textContent = 'Nova regra'
  $('#cancelar').hidden = true
  f.responsavel.disabled = false
  f.responsavel.replaceChildren(el('option', { value: '' }, 'Escolha o técnico'), ...tecnicos.map(t => el('option', { value: t.id }, `${nome(t)} (${t.username})`)))
  montarAuxiliares([])
}

function montarAuxiliares(marcados) {
  $('#busca').value = ''
  $('#auxiliares').replaceChildren(...tecnicos.map(t =>
    el('label', { className: 'marca' }, el('input', { type: 'checkbox', value: t.id, checked: marcados.includes(t.id) }), el('span', {}, `${nome(t)} (${t.username})`))))
  filtrar()
}

function filtrar() {
  const limpar = s => s.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase()
  const q = limpar($('#busca').value), resp = $('#regra').responsavel.value
  document.querySelectorAll('#auxiliares label').forEach(l => {
    const c = l.querySelector('input'), proprio = c.value === resp
    if (proprio) c.checked = false
    l.hidden = proprio || !limpar(l.textContent).includes(q)
  })
}

function editarRegra(r) {
  limparRegra()
  const s = $('#regra').responsavel
  if (![...s.options].some(o => o.value === r.responsavel.id)) return avisar('Este responsável não aparece mais na lista de técnicos do SGP.')
  $('#regra-titulo').textContent = 'Editar regra'
  $('#cancelar').hidden = false
  s.value = r.responsavel.id
  s.disabled = true
  montarAuxiliares(r.auxiliares.map(a => a.id))
  $('#regra').scrollIntoView({ block: 'start' })
}

// ---- período: datas são sempre texto AAAA-MM-DD, para não depender de fuso horário
let de = '', ate = '', mes = new Date()
const iso = d => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
const dataBR = s => s.split('-').reverse().join('/')

function textoPeriodo(i, f) {
  if (!i) return 'Período: todas as datas.'
  if (!f) return `Período: a partir de ${dataBR(i)}, sem data final.`
  return i === f ? `Período: só ${dataBR(i)}.` : `Período: de ${dataBR(i)} até ${dataBR(f)}.`
}

function desenharCalendario() {
  const ano = mes.getFullYear(), m = mes.getMonth(), hoje = iso(new Date())
  $('#mes-nome').textContent = mes.toLocaleDateString('pt-BR', { month: 'long', year: 'numeric' })
  $('#periodo').textContent = textoPeriodo(de, ate)
  const celulas = ['Dom', 'Seg', 'Ter', 'Qua', 'Qui', 'Sex', 'Sáb'].map(d => el('span', { className: 'fraco' }, d))
  for (let i = new Date(ano, m, 1).getDay(); i > 0; i--) celulas.push(el('span'))
  for (let n = 1; n <= new Date(ano, m + 1, 0).getDate(); n++) {
    const d = iso(new Date(ano, m, n)), ponta = d === de || d === ate, dentro = ponta || (ate && d > de && d < ate)
    const b = el('button', { type: 'button', className: `${ponta ? 'ponta' : dentro ? 'dentro' : ''} ${d === hoje ? 'hoje' : ''}`, onclick: () => escolherDia(d) }, String(n))
    b.dataset.dia = d
    b.setAttribute('aria-label', dataBR(d))
    b.setAttribute('aria-pressed', String(!!dentro))
    celulas.push(b)
  }
  $('#dias').replaceChildren(...celulas)
}

function escolherDia(d) {
  if (!de || ate || d < de) { de = d; ate = '' } else ate = d
  desenharCalendario()
  $(`[data-dia="${d}"]`).focus()
}

function mudarMes(n) {
  mes = new Date(mes.getFullYear(), mes.getMonth() + n, 1)
  desenharCalendario()
}
$('#mes-antes').addEventListener('click', () => mudarMes(-1))
$('#mes-depois').addEventListener('click', () => mudarMes(1))
$('#limpar-periodo').addEventListener('click', () => { de = ate = ''; desenharCalendario() })

// ---- configurações
function preencherConfig() {
  const f = $('#config'), minutos = dados.intervalo % 60 === 0
  f.aplicar.checked = dados.aplicar
  f.unidade.value = minutos ? '60' : '1'
  f.tempo.value = minutos ? dados.intervalo / 60 : dados.intervalo
  de = dados.de
  ate = dados.ate
  mes = new Date()
  desenharCalendario()
  f.url.value = dados.config.url
  f.app.value = dados.config.app
  f.token.value = f.senha.value = ''
  $('#campo-senha').hidden = true
}

$('#config').url.addEventListener('input', ev => { $('#campo-senha').hidden = ev.target.value.replace(/\/+$/, '') === dados.config.url })
$('#busca').addEventListener('input', filtrar)
$('#busca').addEventListener('keydown', ev => { if (ev.key === 'Enter') ev.preventDefault() })
$('#regra').responsavel.addEventListener('change', ev => {
  const r = (dados.regras || []).find(x => x.responsavel.id === ev.target.value)
  r ? editarRegra(r) : filtrar()
})
$('#cancelar').addEventListener('click', limparRegra)
document.querySelectorAll('nav button').forEach(b => b.addEventListener('click', () => { avisar(''); aba(b.dataset.aba) }))
$('#consultar').addEventListener('click', ev => fazer(ev.target, async () => {
  await api('POST', 'consultar')
  await new Promise(r => setTimeout(r, 2000))
  await atualizar()
}))
$('#esgotadas button').addEventListener('click', ev => fazer(ev.target, async () => { await api('POST', 'repetir'); await atualizar() }, 'O sistema vai tentar de novo.'))
$('#sair').addEventListener('click', ev => fazer(ev.target, async () => { await api('POST', 'sair'); location.reload() }))

for (const id of ['instalar', 'entrar']) aoEnviar('#' + id, async f => {
  await api('POST', id, Object.fromEntries(new FormData(f)))
  f.reset()
  await iniciar()
})
aoEnviar('#regra', async f => {
  const auxiliares = [...document.querySelectorAll('#auxiliares input:checked')].map(c => c.value)
  await api('PUT', 'regras', { responsavel: f.responsavel.value, auxiliares })
  limparRegra()
  await atualizar()
  avisar('Regra salva.', 'bom')
})
aoEnviar('#config', async f => {
  const mudou = de !== dados.de || ate !== dados.ate
  if (f.aplicar.checked && (!dados.aplicar || mudou)) {
    const quantas = mudou ? 'Para ver antes quais OS seriam alteradas, salve o período com a alteração desligada.'
      : `Pela última consulta, ${dados.situacao.previstas} OS receberiam auxiliares agora.`
    if (!confirm(`O sistema vai alterar as OS no SGP. ${textoPeriodo(de, ate)} ${quantas} Continuar?`)) return
  }
  await api('PUT', 'config', {
    de, ate, aplicar: f.aplicar.checked, intervalo: Number(f.tempo.value) * Number(f.unidade.value),
    url: f.url.value, app: f.app.value, token: f.token.value, senha: f.senha.value
  })
  await atualizar()
  preencherConfig()
  await carregarTecnicos()
  avisar('Configurações salvas.', 'bom')
})
aoEnviar('#usuario', async f => {
  await api('PUT', 'usuarios', { usuario: f.usuario.value, admin: f.admin.checked })
  f.reset()
  await atualizar()
  avisar('Acesso liberado.', 'bom')
})
iniciar().catch(e => avisar(e.message))
