package main

import (
	"compress/gzip"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed painel
var arquivosPainel embed.FS

const (
	cookieSessao    = "sessao"
	duracaoSessao   = 8 * time.Hour
	maxErrosSenha   = 5
	janelaErroSenha = 10 * time.Minute
	maxNaoLiberados = 30 // tentativas somadas de quem não está liberado, por janela
	maxPedidos      = 50
)

type sessao struct {
	usuario string
	expira  time.Time
}

type tentativas struct {
	n     int
	desde time.Time
}

type Web struct {
	arq    *Arquivo
	sinc   *Sincronizador
	codigo string // exigido na instalação; muda a cada início

	mu      sync.Mutex
	sessoes map[string]sessao
	erros   map[string]tentativas
}

func novaWeb(a *Arquivo, s *Sincronizador) *Web {
	return &Web{arq: a, sinc: s, codigo: rand.Text(), sessoes: map[string]sessao{}, erros: map[string]tentativas{}}
}

// falha é um erro que pode ser mostrado ao usuário com o status indicado.
type falha struct {
	status int
	msg    string
}

func (f falha) Error() string { return f.msg }

func ruim(msg string) error { return falha{http.StatusBadRequest, msg} }

type acao func(w http.ResponseWriter, r *http.Request) (any, error)

func responder(w http.ResponseWriter, r *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Accept-Encoding")
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.WriteHeader(status)
	z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	_ = json.NewEncoder(z).Encode(v)
	_ = z.Close()
}

func publica(f acao) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		v, err := f(w, r)
		if err != nil {
			status := http.StatusBadGateway
			if e, ok := errors.AsType[falha](err); ok {
				status = e.status
			}
			responder(w, r, status, map[string]string{"erro": err.Error()})
			return
		}
		if v == nil {
			v = map[string]bool{"ok": true}
		}
		responder(w, r, http.StatusOK, v)
	}
}

// restrita exige sessão de usuário ainda autorizado (e administrador, se pedido).
func (s *Web) restrita(admin bool, f acao) http.HandlerFunc {
	return publica(func(w http.ResponseWriter, r *http.Request) (any, error) {
		u := s.logado(r)
		if u == nil {
			return nil, falha{http.StatusUnauthorized, "Entre novamente."}
		}
		if admin && !u.Admin {
			return nil, falha{http.StatusForbidden, "Só administradores podem fazer isso."}
		}
		return f(w, r)
	})
}

func (s *Web) rotas() http.Handler {
	m := http.NewServeMux()
	raiz, _ := fs.Sub(arquivosPainel, "painel")
	m.Handle("GET /", http.FileServerFS(raiz))
	m.HandleFunc("GET /saude", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	m.HandleFunc("GET /api/estado", publica(s.estado))
	m.HandleFunc("POST /api/instalar", publica(s.instalar))
	m.HandleFunc("POST /api/entrar", publica(s.entrar))
	m.HandleFunc("POST /api/sair", publica(s.sair))
	m.HandleFunc("GET /api/painel", s.restrita(false, s.painel))
	m.HandleFunc("GET /api/tecnicos", s.restrita(false, s.tecnicos))
	m.HandleFunc("PUT /api/regras", s.restrita(false, s.salvarRegra))
	m.HandleFunc("DELETE /api/regras/{id}", s.restrita(false, s.excluirRegra))
	m.HandleFunc("POST /api/consultar", s.restrita(false, func(http.ResponseWriter, *http.Request) (any, error) {
		s.sinc.Agora()
		return nil, nil
	}))
	m.HandleFunc("POST /api/repetir", s.restrita(false, s.repetir))
	m.HandleFunc("PUT /api/config", s.restrita(true, s.salvarConfig))
	m.HandleFunc("PUT /api/usuarios", s.restrita(true, s.salvarUsuario))
	m.HandleFunc("DELETE /api/pedidos/{usuario}", s.restrita(true, s.recusarPedido))
	m.HandleFunc("DELETE /api/usuarios/{usuario}", s.restrita(true, s.excluirUsuario))

	protegido := http.NewCrossOriginProtection().Handler(m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		protegido.ServeHTTP(w, r)
	})
}

func corpo(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return ruim("Dados inválidos.")
	}
	return nil
}

// ---- sessão

func (s *Web) logado(r *http.Request) *Usuario {
	c, err := r.Cookie(cookieSessao)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	ses, ok := s.sessoes[c.Value]
	s.mu.Unlock()
	if !ok || time.Now().After(ses.expira) {
		return nil
	}
	d := s.arq.Ler()
	if !d.Configurado {
		return nil
	}
	return d.usuario(ses.usuario) // nil se o acesso foi retirado
}

func (s *Web) abrirSessao(w http.ResponseWriter, r *http.Request, usuario string) {
	id := rand.Text()
	agora := time.Now()
	s.mu.Lock()
	for k, v := range s.sessoes {
		if agora.After(v.expira) {
			delete(s.sessoes, k)
		}
	}
	s.sessoes[id] = sessao{usuario, agora.Add(duracaoSessao)}
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieSessao, Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", MaxAge: int(duracaoSessao.Seconds())})
}

func (s *Web) estado(_ http.ResponseWriter, r *http.Request) (any, error) {
	saida := map[string]any{"configurado": s.arq.Ler().Configurado}
	if u := s.logado(r); u != nil {
		saida["usuario"], saida["admin"] = u.Usuario, u.Admin
	}
	return saida, nil
}

// tentar conta a tentativa antes de consultar o SGP; o acerto zera a conta.
func (s *Web) tentar(usuario string, limite int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, t := range s.erros {
		if time.Since(t.desde) > janelaErroSenha {
			delete(s.erros, k)
		}
	}
	k := strings.ToLower(usuario)
	t, ok := s.erros[k]
	if !ok {
		t.desde = time.Now()
	}
	if t.n >= limite {
		return false
	}
	t.n++
	s.erros[k] = t
	return true
}

func (s *Web) conferirSenha(r *http.Request, cfg Config, usuario, senha string) (string, error) {
	if !s.tentar(usuario, maxErrosSenha) {
		return "", falha{http.StatusTooManyRequests, "Muitas tentativas. Aguarde 10 minutos."}
	}
	nome, err := novoSGP(cfg).Entrar(r.Context(), usuario, senha)
	if errors.Is(err, errCredencial) {
		return "", falha{http.StatusForbidden, "Usuário ou senha incorretos, ou usuário desabilitado no SGP."}
	}
	// Certo, ou SGP fora do ar: não conta como erro de senha.
	s.mu.Lock()
	delete(s.erros, strings.ToLower(usuario))
	s.mu.Unlock()
	return nome, err
}

func (s *Web) entrar(w http.ResponseWriter, r *http.Request) (any, error) {
	var p struct{ Usuario, Senha string }
	if err := corpo(r, &p); err != nil {
		return nil, err
	}
	p.Usuario = strings.TrimSpace(p.Usuario)
	d := s.arq.Ler()
	if !d.Configurado {
		return nil, falha{http.StatusConflict, "O sistema ainda não foi configurado."}
	}
	if p.Usuario == "" || len(p.Usuario) > 150 {
		return nil, ruim("Informe o usuário do SGP.")
	}
	// A chave "" soma todos os não liberados: impede usar o painel para testar senhas no SGP em massa.
	if d.usuario(p.Usuario) == nil && !s.tentar("", maxNaoLiberados) {
		return nil, falha{http.StatusTooManyRequests, "Muitas tentativas. Aguarde 10 minutos."}
	}
	nome, err := s.conferirSenha(r, d.Config, p.Usuario, p.Senha)
	if err != nil {
		return nil, err
	}
	if s.arq.Ler().usuario(nome) == nil {
		return nil, s.pedirAcesso(nome)
	}
	s.abrirSessao(w, r, nome)
	return nil, nil
}

// pedirAcesso registra quem provou ser usuário ativo do SGP, para o administrador liberar.
func (s *Web) pedirAcesso(nome string) error {
	err := s.arq.Alterar(func(d *Dados) error {
		if !slices.Contains(d.Pedidos, nome) {
			if len(d.Pedidos) >= maxPedidos {
				return falha{http.StatusForbidden, "Há pedidos de acesso demais. Fale com o administrador."}
			}
			d.Pedidos = append(d.Pedidos, nome)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return falha{http.StatusForbidden, "Senha correta, mas o seu usuário ainda não foi liberado. O pedido foi enviado ao administrador do painel."}
}

func (s *Web) recusarPedido(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.arq.Alterar(func(d *Dados) error {
		d.Pedidos = slices.DeleteFunc(d.Pedidos, func(u string) bool { return strings.EqualFold(u, r.PathValue("usuario")) })
		return nil
	})
}

func (s *Web) sair(w http.ResponseWriter, r *http.Request) (any, error) {
	if c, err := r.Cookie(cookieSessao); err == nil {
		s.mu.Lock()
		delete(s.sessoes, c.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: cookieSessao, Path: "/", MaxAge: -1, HttpOnly: true})
	return nil, nil
}

func (s *Web) instalar(w http.ResponseWriter, r *http.Request) (any, error) {
	var p struct{ Codigo, URL, App, Token, Usuario, Senha string }
	if err := corpo(r, &p); err != nil {
		return nil, err
	}
	if s.arq.Ler().Configurado {
		return nil, falha{http.StatusConflict, "O sistema já foi configurado."}
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToUpper(strings.TrimSpace(p.Codigo))), []byte(s.codigo)) != 1 {
		return nil, falha{http.StatusForbidden, "Código de instalação incorreto. Ele aparece no log do container."}
	}
	endereco, err := normalizarURL(p.URL)
	if err != nil {
		return nil, ruim(err.Error())
	}
	cfg := Config{URL: endereco, App: strings.TrimSpace(p.App), Token: strings.TrimSpace(p.Token)}
	if cfg.App == "" || cfg.Token == "" {
		return nil, ruim("Informe o App e o token do SGP.")
	}
	nome, err := s.conferirSenha(r, cfg, strings.TrimSpace(p.Usuario), p.Senha)
	if err != nil {
		return nil, err
	}
	tecnicos, err := novoSGP(cfg).Tecnicos(r.Context())
	if err != nil {
		return nil, err
	}
	err = s.arq.Alterar(func(d *Dados) error {
		if d.Configurado {
			return falha{http.StatusConflict, "O sistema já foi configurado."}
		}
		cfg.De, cfg.Ate = d.Config.De, d.Config.Ate
		cfg.Intervalo = max(d.Config.Intervalo, intervaloMin)
		d.Config, d.Configurado = cfg, true // Aplicar fica desligado: começa em simulação
		if u := d.usuario(nome); u != nil {
			u.Admin = true
		} else {
			d.Usuarios = append(d.Usuarios, Usuario{nome, true})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	log.Printf("sistema configurado")
	s.sinc.guardarTecnicos(tecnicos)
	s.abrirSessao(w, r, nome)
	s.sinc.Agora()
	return nil, nil
}

// ---- painel

func (s *Web) painel(_ http.ResponseWriter, r *http.Request) (any, error) {
	d := s.arq.Ler()
	esgotadas := 0
	for _, f := range d.Falhas {
		if f.Tentativas >= maxTentativas {
			esgotadas++
		}
	}
	saida := map[string]any{
		"regras": d.Regras, "historico": d.Historico, "situacao": s.sinc.Situacao(), "esgotadas": esgotadas,
		"aplicar": d.Config.Aplicar, "intervalo": d.Config.Intervalo,
		"de": d.Config.De, "ate": d.Config.Ate,
	}
	if u := s.logado(r); u != nil && u.Admin {
		// O token nunca sai do servidor.
		saida["config"] = map[string]any{"url": d.Config.URL, "app": d.Config.App}
		saida["usuarios"], saida["pedidos"] = d.Usuarios, d.Pedidos
	}
	return saida, nil
}

func (s *Web) tecnicos(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.sinc.Tecnicos(r.Context())
}

func (s *Web) salvarRegra(_ http.ResponseWriter, r *http.Request) (any, error) {
	var p struct {
		Responsavel string
		Auxiliares  []string
	}
	if err := corpo(r, &p); err != nil {
		return nil, err
	}
	tecnicos, err := s.sinc.Tecnicos(r.Context())
	if err != nil {
		return nil, err
	}
	achar := func(id string) (Tecnico, error) {
		i := slices.IndexFunc(tecnicos, func(t Tecnico) bool { return id != "" && string(t.ID) == id })
		if i < 0 {
			return Tecnico{}, ruim("Técnico não encontrado no SGP.")
		}
		return tecnicos[i], nil
	}
	var regra Regra
	if regra.Responsavel, err = achar(p.Responsavel); err != nil {
		return nil, err
	}
	for _, id := range p.Auxiliares {
		if id == p.Responsavel {
			return nil, ruim("O responsável não pode ser auxiliar dele mesmo.")
		}
		t, err := achar(id)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(regra.Auxiliares, t) {
			regra.Auxiliares = append(regra.Auxiliares, t)
		}
	}
	if len(regra.Auxiliares) == 0 {
		return nil, ruim("Escolha pelo menos um auxiliar.")
	}
	err = s.arq.Alterar(func(d *Dados) error {
		if atual := d.regra(p.Responsavel); atual != nil {
			*atual = regra
		} else {
			d.Regras = append(d.Regras, regra)
		}
		return nil
	})
	s.sinc.Agora()
	return nil, err
}

func (s *Web) excluirRegra(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	err := s.arq.Alterar(func(d *Dados) error {
		d.Regras = slices.DeleteFunc(d.Regras, func(x Regra) bool { return string(x.Responsavel.ID) == id })
		return nil
	})
	s.sinc.Agora()
	return nil, err
}

func (s *Web) repetir(http.ResponseWriter, *http.Request) (any, error) {
	err := s.arq.Alterar(func(d *Dados) error {
		for id, f := range d.Falhas {
			f.Tentativas = 0 // mantém o responsável original, para notar se ele mudou
			d.Falhas[id] = f
		}
		return nil
	})
	s.sinc.Agora()
	return nil, err
}

func (s *Web) salvarConfig(_ http.ResponseWriter, r *http.Request) (any, error) {
	var p struct {
		URL, App, Token, Senha, De, Ate string
		Intervalo                       int
		Aplicar                         bool
	}
	if err := corpo(r, &p); err != nil {
		return nil, err
	}
	if p.Intervalo < intervaloMin || p.Intervalo > intervaloMax {
		return nil, ruim("O tempo de consulta deve ficar entre 10 segundos e 24 horas.")
	}
	for _, dia := range []string{p.De, p.Ate} {
		if _, err := time.Parse("2006-01-02", dia); dia != "" && err != nil {
			return nil, ruim("Data inválida.")
		}
	}
	if p.Ate != "" && (p.De == "" || p.Ate < p.De) {
		return nil, ruim("O período precisa de uma data inicial que não seja depois da final.")
	}
	antiga := s.arq.Ler().Config
	nova := Config{App: strings.TrimSpace(p.App), Token: strings.TrimSpace(p.Token), Intervalo: p.Intervalo, Aplicar: p.Aplicar, De: p.De, Ate: p.Ate}
	var err error
	if nova.URL, err = normalizarURL(p.URL); err != nil {
		return nil, ruim(err.Error())
	}
	if nova.App == "" {
		return nil, ruim("Informe o App do SGP.")
	}
	if nova.URL != antiga.URL {
		// Não envia o token guardado a outro endereço e evita trancar todos para fora.
		if nova.Token == "" || p.Senha == "" {
			return nil, ruim("Para trocar a URL, informe também o token e a sua senha do SGP.")
		}
		u := s.logado(r)
		if u == nil {
			return nil, falha{http.StatusUnauthorized, "Entre novamente."}
		}
		if _, err := s.conferirSenha(r, nova, u.Usuario, p.Senha); err != nil {
			return nil, err
		}
	}
	if nova.Token == "" {
		nova.Token = antiga.Token
	}
	if nova.URL != antiga.URL || nova.App != antiga.App || nova.Token != antiga.Token {
		tecnicos, err := novoSGP(nova).Tecnicos(r.Context())
		if err != nil {
			return nil, err
		}
		s.sinc.guardarTecnicos(tecnicos)
	}
	err = s.arq.Alterar(func(d *Dados) error { d.Config = nova; return nil })
	s.sinc.Agora()
	return nil, err
}

func (s *Web) salvarUsuario(_ http.ResponseWriter, r *http.Request) (any, error) {
	var p struct {
		Usuario string
		Admin   bool
	}
	if err := corpo(r, &p); err != nil {
		return nil, err
	}
	p.Usuario = strings.TrimSpace(p.Usuario)
	if p.Usuario == "" || len(p.Usuario) > 150 {
		return nil, ruim("Informe o usuário do SGP.")
	}
	return nil, s.arq.Alterar(func(d *Dados) error {
		if u := d.usuario(p.Usuario); u != nil {
			u.Admin = p.Admin
		} else {
			d.Usuarios = append(d.Usuarios, Usuario{p.Usuario, p.Admin})
		}
		d.Pedidos = slices.DeleteFunc(d.Pedidos, func(u string) bool { return strings.EqualFold(u, p.Usuario) })
		return exigirAdmin(d)
	})
}

func (s *Web) excluirUsuario(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.arq.Alterar(func(d *Dados) error {
		d.Usuarios = slices.DeleteFunc(d.Usuarios, func(u Usuario) bool { return strings.EqualFold(u.Usuario, r.PathValue("usuario")) })
		return exigirAdmin(d)
	})
}

func exigirAdmin(d *Dados) error {
	if !slices.ContainsFunc(d.Usuarios, func(u Usuario) bool { return u.Admin }) {
		return ruim("É preciso manter pelo menos um administrador.")
	}
	return nil
}
