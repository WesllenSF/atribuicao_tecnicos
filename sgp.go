package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const limiteResposta = 32 << 20

var errCredencial = errors.New("usuário ou senha inválidos")

// erroHTTP é uma resposta do SGP diferente de 200 (a conexão em si funcionou).
type erroHTTP struct {
	status int
	msg    string
}

func (e erroHTTP) Error() string {
	switch {
	case e.status == 401 || e.status == 403:
		return fmt.Sprintf("o SGP recusou o acesso (HTTP %d): confira o App, o token e as permissões", e.status)
	case e.status >= 300 && e.status < 400:
		return fmt.Sprintf("o SGP redirecionou (HTTP %d): confira a URL", e.status)
	case e.msg != "":
		return fmt.Sprintf("o SGP respondeu HTTP %d: %s", e.status, e.msg)
	}
	return fmt.Sprintf("o SGP respondeu HTTP %d", e.status)
}

// texto aceita string, número ou null no JSON: a API mistura os tipos.
type texto string

func (t *texto) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*t = ""
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*t = texto(strings.TrimSpace(s))
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*t = texto(n.String())
	return nil
}

type Tecnico struct {
	ID       texto `json:"id"`
	Username texto `json:"username"`
	Nome     texto `json:"nome"`
}

func (t Tecnico) rotulo() string {
	if t.Nome != "" {
		return string(t.Nome)
	}
	return string(t.Username)
}

type OS struct {
	ID          texto   `json:"id"`
	Status      texto   `json:"status_id"`
	Responsavel texto   `json:"responsavel"`
	Auxiliares  []texto `json:"tecnicos_auxiliares"`
	Agendamento texto   `json:"data_agendamento"`
}

// dia devolve a data de agendamento como AAAA-MM-DD, ou "" se não houver ou não for reconhecida.
func (o OS) dia() string {
	s := string(o.Agendamento)
	if len(s) < 10 {
		return ""
	}
	for _, formato := range []string{"2006-01-02", "02/01/2006"} {
		if t, err := time.Parse(formato, s[:10]); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return ""
}

type SGP struct {
	cfg  Config
	http *http.Client
}

func novoSGP(c Config) *SGP {
	return &SGP{c, &http.Client{
		Timeout: 60 * time.Second,
		// Seguir um redirecionamento poderia levar a senha ou o token a outro endereço.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func normalizarURL(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("URL do SGP inválida. Exemplo: https://sgp.exemplo.com.br")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && os.Getenv("PERMITIR_HTTP") == "1") {
		return "", errors.New("a URL do SGP precisa começar com https://")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func (s *SGP) enviar(req *http.Request, destino any) error {
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("sem conexão com o SGP: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limiteResposta))
	if err != nil {
		return fmt.Errorf("resposta do SGP interrompida: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var m struct {
			Msg    texto `json:"msg"`
			Detail texto `json:"detail"`
		}
		_ = json.Unmarshal(b, &m)
		msg := []rune(string(m.Msg + m.Detail))
		return erroHTTP{resp.StatusCode, string(msg[:min(len(msg), 200)])}
	}
	if destino == nil {
		return nil
	}
	if err := json.Unmarshal(b, destino); err != nil {
		return errors.New("o SGP respondeu em formato inesperado: confira a URL, o App e o token")
	}
	return nil
}

func (s *SGP) post(ctx context.Context, caminho string, f url.Values, destino any) error {
	f.Set("app", s.cfg.App)
	f.Set("token", s.cfg.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.URL+caminho, strings.NewReader(f.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return s.enviar(req, destino)
}

// Entrar confere usuário e senha no próprio SGP e devolve o nome de usuário.
func (s *SGP) Entrar(ctx context.Context, usuario, senha string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.URL+"/api/auth/info/", nil)
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(usuario, senha)
	var r struct {
		Usuario texto `json:"usuario"`
	}
	err = s.enviar(req, &r)
	var h erroHTTP
	if errors.As(err, &h) && (h.status == 401 || h.status == 403) {
		return "", errCredencial
	}
	if err != nil {
		return "", err
	}
	if r.Usuario == "" || !strings.EqualFold(string(r.Usuario), usuario) {
		return "", errCredencial
	}
	return string(r.Usuario), nil
}

func (s *SGP) Tecnicos(ctx context.Context) ([]Tecnico, error) {
	var lista []Tecnico
	if err := s.post(ctx, "/api/ura/tecnicos/", url.Values{}, &lista); err != nil {
		return nil, err
	}
	if len(lista) == 0 {
		return nil, errors.New("o SGP não devolveu nenhum técnico: confira as permissões do token")
	}
	return lista, nil
}

// Abertas lista as OS não encerradas: 0 = Aberta, 2 = Em execução, 3 = Pendente.
func (s *SGP) Abertas(ctx context.Context) (map[string]OS, error) {
	const limite = 1000
	saida := map[string]OS{}
	for _, status := range []string{"0", "2", "3"} {
		for offset := 0; ; {
			var r struct {
				Paginacao *struct {
					Total int `json:"total"`
				} `json:"paginacao"`
				Ordens []OS `json:"ordens_servicos"`
			}
			f := url.Values{"status": {status}, "offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(limite)}}
			if err := s.post(ctx, "/api/ura/ordemservico/list/", f, &r); err != nil {
				return nil, err
			}
			if r.Paginacao == nil {
				return nil, errors.New("o SGP não devolveu a lista de OS: confira as permissões do token")
			}
			for _, o := range r.Ordens {
				if o.ID == "" {
					return nil, errors.New("o SGP devolveu uma OS sem ID: o formato da API mudou?")
				}
				if string(o.Status) == status { // garante que OS encerrada nunca passe
					saida[string(o.ID)] = o
				}
			}
			offset += len(r.Ordens)
			if len(r.Ordens) == 0 || offset >= r.Paginacao.Total {
				break
			}
		}
	}
	return saida, nil
}

func (s *SGP) AdicionarAuxiliar(ctx context.Context, os, tecnico string) error {
	return s.post(ctx, "/api/os/update/id/"+url.PathEscape(os)+"/", url.Values{"tecnico_auxiliar_adicionar": {tecnico}}, nil)
}
