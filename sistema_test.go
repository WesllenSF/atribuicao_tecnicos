package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

type osFalsa struct {
	Status      int
	Responsavel string
	Auxiliares  []string
	Agendamento any
}

// sgpFalso imita os endpoints usados, com o formato da documentação pública.
type sgpFalso struct {
	mu       sync.Mutex
	os       map[int]*osFalsa
	updates  int
	mentir   bool // responde sucesso sem alterar
	quebrado int  // status HTTP forçado na alteração
	logins   int
	pagina   int // limite máximo por página; 0 = o pedido
}

var nomes = map[string]string{"1": "Ana Lima", "2": "Beto", "3": "Caio", "4": "Repetido", "5": "Repetido"}

func (f *sgpFalso) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/api/auth/info/" {
		f.logins++
		u, s, _ := r.BasicAuth()
		if s != "certa" {
			w.WriteHeader(401)
			return
		}
		fmt.Fprintf(w, `{"usuario":%q,"usuario_id":3}`, u)
		return
	}
	if r.FormValue("token") != "tk" || r.FormValue("app") != "app" {
		w.WriteHeader(403)
		return
	}
	switch {
	case r.URL.Path == "/api/ura/tecnicos/":
		fmt.Fprint(w, `[{"id":1,"username":"ana","nome":"Ana Lima"},{"id":2,"username":"beto","nome":"Beto"},{"id":3,"username":"caio","nome":"Caio"},{"id":4,"username":"r1","nome":"Repetido"},{"id":5,"username":"r2","nome":"Repetido"}]`)
	case r.URL.Path == "/api/ura/ordemservico/list/":
		var offset, limite int
		fmt.Sscan(r.FormValue("offset"), &offset)
		fmt.Sscan(r.FormValue("limit"), &limite)
		if f.pagina > 0 {
			limite = f.pagina
		}
		var ids []int
		for id, o := range f.os {
			if fmt.Sprint(o.Status) == r.FormValue("status") {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		lista := []any{}
		for _, id := range ids[min(offset, len(ids)):min(offset+limite, len(ids))] {
			o := f.os[id]
			lista = append(lista, map[string]any{"id": id, "status_id": o.Status, "responsavel": o.Responsavel, "tecnicos_auxiliares": o.Auxiliares, "data_agendamento": o.Agendamento})
		}
		json.NewEncoder(w).Encode(map[string]any{"paginacao": map[string]int{"total": len(ids)}, "ordens_servicos": lista})
	case strings.HasPrefix(r.URL.Path, "/api/os/update/id/"):
		f.updates++
		if f.quebrado != 0 {
			w.WriteHeader(f.quebrado)
			return
		}
		var id int
		fmt.Sscan(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/os/update/id/"), "/"), &id)
		if !f.mentir {
			f.os[id].Auxiliares = append(f.os[id].Auxiliares, nomes[r.FormValue("tecnico_auxiliar_adicionar")])
		}
		fmt.Fprintf(w, `{"msg":"OS alterada com sucesso","os_id":%d}`, id)
	default:
		w.WriteHeader(404)
	}
}

func montar(t *testing.T, ordens map[int]*osFalsa) (*sgpFalso, *Sincronizador) {
	t.Helper()
	t.Setenv("PERMITIR_HTTP", "1")
	f := &sgpFalso{os: ordens}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	a, err := abrirArquivo(filepath.Join(t.TempDir(), "dados.json"))
	if err != nil {
		t.Fatal(err)
	}
	err = a.Alterar(func(d *Dados) error {
		d.Configurado = true
		d.Config = Config{URL: srv.URL, App: "app", Token: "tk", Intervalo: 60, Aplicar: true}
		d.Regras = []Regra{{Tecnico{"1", "ana", "Ana Lima"}, []Tecnico{{"2", "beto", "Beto"}, {"3", "caio", "Caio"}}}}
		d.Usuarios = []Usuario{{"chefe", true}, {"comum", false}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, novoSincronizador(a)
}

func consultar(t *testing.T, s *Sincronizador) Situacao {
	t.Helper()
	sit, err := s.executar(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sit
}

func TestAplicaNasNaoEncerradasESomaAosManuais(t *testing.T) {
	f, s := montar(t, map[int]*osFalsa{
		10: {0, "ANA", nil, nil},
		11: {2, "Ana  Lima", []string{"Caio"}, nil},
		12: {3, "ana", []string{"Repetido"}, nil},
		13: {1, "ana", nil, nil},
		14: {0, "Beto", nil, nil},
		15: {0, "", nil, nil},
	})
	consultar(t, s)
	quer := map[int]string{10: "Beto Caio", 11: "Caio Beto", 12: "Repetido Beto Caio", 13: "", 14: "", 15: ""}
	for id, q := range quer {
		if got := strings.Join(f.os[id].Auxiliares, " "); got != q {
			t.Errorf("OS %d: auxiliares %q, esperado %q", id, got, q)
		}
	}
	if d := s.arq.Ler(); len(d.Historico) != 3 || len(d.Tratadas) != 3 {
		t.Errorf("histórico %d, tratadas %d", len(d.Historico), len(d.Tratadas))
	}
}

func TestCadaOSUmaUnicaVez(t *testing.T) {
	f, s := montar(t, map[int]*osFalsa{10: {0, "ana", nil, nil}, 11: {0, "ana", []string{"Beto", "Caio"}, nil}})
	consultar(t, s)
	n := f.updates
	f.os[10].Auxiliares = nil // retirado à mão no SGP
	f.os[11].Auxiliares = nil
	consultar(t, s)
	f.os[10].Responsavel = "Beto"
	s.arq.Alterar(func(d *Dados) error {
		d.Regras = append(d.Regras, Regra{Tecnico{"2", "beto", "Beto"}, []Tecnico{{"3", "caio", "Caio"}}})
		return nil
	})
	consultar(t, s)
	if f.updates != n {
		t.Fatalf("mexeu em OS já tratada: %d alterações a mais", f.updates-n)
	}
}

func TestSimulacaoNaoAltera(t *testing.T) {
	f, s := montar(t, map[int]*osFalsa{10: {0, "ana", nil, nil}})
	s.arq.Alterar(func(d *Dados) error { d.Config.Aplicar = false; return nil })
	sit := consultar(t, s)
	if f.updates != 0 || sit.Previstas != 1 || len(s.arq.Ler().Tratadas) != 0 {
		t.Fatalf("updates=%d previstas=%d", f.updates, sit.Previstas)
	}
}

func TestNomeRepetidoNaoAlteraEAvisa(t *testing.T) {
	f, s := montar(t, map[int]*osFalsa{10: {0, "Repetido", nil, nil}, 11: {0, "r1", nil, nil}})
	s.arq.Alterar(func(d *Dados) error {
		d.Regras = []Regra{{Tecnico{"4", "r1", "Repetido"}, []Tecnico{{"2", "beto", "Beto"}}}}
		return nil
	})
	sit := consultar(t, s)
	if len(f.os[10].Auxiliares) != 0 || len(f.os[11].Auxiliares) != 1 || len(sit.Avisos) != 1 {
		t.Fatalf("10=%v 11=%v avisos=%v", f.os[10].Auxiliares, f.os[11].Auxiliares, sit.Avisos)
	}
}

func TestConfirmaEDesisteDepoisDasTentativas(t *testing.T) {
	f, s := montar(t, map[int]*osFalsa{10: {0, "ana", nil, nil}})
	f.mentir = true
	for range maxTentativas + 3 {
		consultar(t, s)
	}
	if f.updates != 2*maxTentativas {
		t.Fatalf("%d alterações, esperado %d", f.updates, 2*maxTentativas)
	}
	if d := s.arq.Ler(); d.Historico[0].Erro == "" || len(d.Tratadas) != 0 {
		t.Fatal("falha não registrada")
	}
}

func TestResponsavelMudouDuranteAsTentativas(t *testing.T) {
	f, s := montar(t, map[int]*osFalsa{10: {0, "ana", nil, nil}})
	f.quebrado = 500
	consultar(t, s)
	f.quebrado, f.os[10].Responsavel = 0, "beto"
	consultar(t, s)
	f.os[10].Responsavel = "ana"
	consultar(t, s)
	if len(f.os[10].Auxiliares) != 0 {
		t.Fatal("mexeu em OS que trocou de responsável")
	}
}

func TestSGPForaNaoGastaTentativas(t *testing.T) {
	f, s := montar(t, map[int]*osFalsa{10: {0, "ana", nil, nil}})
	f.quebrado = 503
	if _, err := s.executar(context.Background()); err == nil {
		t.Fatal("esperava erro")
	}
	if len(s.arq.Ler().Falhas) != 0 {
		t.Fatal("contou tentativa")
	}
}

func TestPaginacaoELotes(t *testing.T) {
	ordens := map[int]*osFalsa{}
	for i := range 55 {
		ordens[i+1] = &osFalsa{0, "ana", nil, nil}
	}
	f, s := montar(t, ordens)
	f.pagina = 7
	consultar(t, s)
	if f.updates != 110 || len(s.arq.Ler().Tratadas) != 55 {
		t.Fatalf("updates=%d tratadas=%d", f.updates, len(s.arq.Ler().Tratadas))
	}
}

// ---- web

type navegador struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
}

func (n *navegador) pedir(metodo, caminho, corpo string) (int, string) {
	r := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	if n.cookie != nil {
		r.AddCookie(n.cookie)
	}
	w := httptest.NewRecorder()
	n.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		n.cookie = c
	}
	return w.Code, w.Body.String()
}

func (n *navegador) espera(status int, metodo, caminho, corpo string) string {
	n.t.Helper()
	s, b := n.pedir(metodo, caminho, corpo)
	if s != status {
		n.t.Fatalf("%s %s: HTTP %d, esperado %d: %s", metodo, caminho, s, status, b)
	}
	return b
}

func TestAcesso(t *testing.T) {
	_, s := montar(t, nil)
	w := novaWeb(s.arq, s)
	n := &navegador{t: t, h: w.rotas()}
	n.espera(200, "GET", "/", "")
	n.espera(401, "GET", "/api/painel", "")
	n.espera(403, "POST", "/api/entrar", `{"usuario":"comum","senha":"errada"}`)
	n.espera(200, "POST", "/api/entrar", `{"usuario":"comum","senha":"certa"}`)
	if b := n.espera(200, "GET", "/api/painel", ""); strings.Contains(b, `"config"`) || strings.Contains(b, "usuarios") {
		t.Fatal("usuário comum vê a configuração")
	}
	n.espera(403, "PUT", "/api/config", `{}`)
	n.espera(403, "PUT", "/api/usuarios", `{"usuario":"comum","admin":true}`)
	n.espera(200, "PUT", "/api/regras", `{"responsavel":"2","auxiliares":["1"]}`)
	n.espera(400, "PUT", "/api/regras", `{"responsavel":"2","auxiliares":["2"]}`)
	n.espera(400, "PUT", "/api/regras", `{"responsavel":"2","auxiliares":["99"]}`)
	n.espera(200, "DELETE", "/api/regras/2", "")

	chefe := &navegador{t: t, h: n.h}
	chefe.espera(200, "POST", "/api/entrar", `{"usuario":"Chefe","senha":"certa"}`)
	if b := chefe.espera(200, "GET", "/api/painel", ""); strings.Contains(b, `"tk"`) || strings.Contains(b, "token") {
		t.Fatal("token exposto")
	}
	chefe.espera(400, "DELETE", "/api/usuarios/chefe", "")
	chefe.espera(200, "DELETE", "/api/usuarios/comum", "")
	n.espera(401, "GET", "/api/painel", "") // perde o acesso na hora

	url := s.arq.Ler().Config.URL
	chefe.espera(400, "PUT", "/api/config", `{"url":"`+url+`","app":"app","intervalo":5}`)
	chefe.espera(200, "PUT", "/api/config", `{"url":"`+url+`","app":"app","intervalo":30,"aplicar":true}`)
	if c := s.arq.Ler().Config; c.Token != "tk" || c.Intervalo != 30 || !c.Aplicar {
		t.Fatalf("configuração não salva: intervalo %d", c.Intervalo)
	}
	chefe.espera(400, "PUT", "/api/config", `{"url":"http://192.0.2.1","app":"app","intervalo":30}`)
	chefe.espera(502, "PUT", "/api/config", `{"url":"`+url+`","app":"app","token":"errado","intervalo":30}`)
}

func TestPeriodoDeAgendamento(t *testing.T) {
	f, s := montar(t, map[int]*osFalsa{
		1: {0, "ana", nil, "2026-12-26"},
		2: {0, "ana", nil, "2026-12-27"},
		3: {0, "ana", nil, "2026-12-28T23:59:00"},
		4: {0, "ana", nil, "2026-12-29"},
		5: {0, "ana", nil, nil},
		6: {0, "ana", nil, "27/12/2026 10:00"},
		7: {1, "ana", nil, "2026-12-27"},
		8: {0, "ana", nil, "amanhã cedo"},
	})
	periodo := func(de, ate string) {
		s.arq.Alterar(func(d *Dados) error { d.Config.De, d.Config.Ate = de, ate; return nil })
	}
	confere := func(quando string, quer ...int) {
		t.Helper()
		var tem []int
		for id, o := range f.os {
			if len(o.Auxiliares) > 0 {
				tem = append(tem, id)
			}
		}
		slices.Sort(tem)
		if !slices.Equal(tem, quer) {
			t.Fatalf("%s: alterou %v, esperado %v", quando, tem, quer)
		}
	}
	periodo("2026-12-27", "2026-12-28")
	if sit := consultar(t, s); len(sit.Avisos) != 1 {
		t.Fatalf("avisos: %v", sit.Avisos)
	}
	confere("dois dias", 2, 3, 6)
	f.os[1].Agendamento = "2026-12-28"
	consultar(t, s)
	confere("reagendada para dentro", 1, 2, 3, 6)
	periodo("2026-12-29", "")
	consultar(t, s)
	confere("sem data final", 1, 2, 3, 4, 6)
	periodo("", "")
	consultar(t, s)
	confere("todas", 1, 2, 3, 4, 5, 6, 8)
}

func TestPeriodoInvalido(t *testing.T) {
	_, s := montar(t, nil)
	n := &navegador{t: t, h: novaWeb(s.arq, s).rotas()}
	n.espera(200, "POST", "/api/entrar", `{"usuario":"chefe","senha":"certa"}`)
	salvar := func(status int, de, ate string) {
		t.Helper()
		n.espera(status, "PUT", "/api/config", fmt.Sprintf(`{"url":%q,"app":"app","intervalo":60,"de":%q,"ate":%q}`, s.arq.Ler().Config.URL, de, ate))
	}
	salvar(400, "2026-12-28", "2026-12-27")
	salvar(400, "", "2026-12-27")
	salvar(400, "2026-02-30", "")
	salvar(200, "2026-12-27", "2026-12-28")
	if c := s.arq.Ler().Config; c.De != "2026-12-27" || c.Ate != "2026-12-28" {
		t.Fatal("período não salvo")
	}
}

// BUG-001: a aba Acesso sugeria a lista de técnicos como se fosse a de usuários.
func TestBug001PedidoDeAcesso(t *testing.T) {
	f, s := montar(t, nil)
	h := novaWeb(s.arq, s).rotas()
	novo, chefe := &navegador{t: t, h: h}, &navegador{t: t, h: h}
	novo.espera(403, "POST", "/api/entrar", `{"usuario":"financeiro","senha":"errada"}`)
	if len(s.arq.Ler().Pedidos) != 0 {
		t.Fatal("senha errada virou pedido")
	}
	for range 2 {
		novo.espera(403, "POST", "/api/entrar", `{"usuario":"financeiro","senha":"certa"}`)
	}
	novo.espera(401, "GET", "/api/painel", "")
	chefe.espera(200, "POST", "/api/entrar", `{"usuario":"chefe","senha":"certa"}`)
	if b := chefe.espera(200, "GET", "/api/painel", ""); !strings.Contains(b, `"pedidos":["financeiro"]`) {
		t.Fatalf("pedido não aparece: %s", b)
	}
	chefe.espera(200, "PUT", "/api/usuarios", `{"usuario":"financeiro"}`)
	if len(s.arq.Ler().Pedidos) != 0 {
		t.Fatal("pedido continuou depois de liberar")
	}
	novo.espera(200, "POST", "/api/entrar", `{"usuario":"financeiro","senha":"certa"}`)
	novo.espera(403, "DELETE", "/api/pedidos/x", "")

	antes := f.logins
	for i := range maxNaoLiberados + 5 {
		novo.pedir("POST", "/api/entrar", fmt.Sprintf(`{"usuario":"u%d","senha":"x"}`, i))
	}
	if f.logins-antes > maxNaoLiberados {
		t.Fatal("sem limite para não liberados")
	}
	chefe.espera(200, "POST", "/api/entrar", `{"usuario":"chefe","senha":"certa"}`) // liberados não são afetados
}

func TestBloqueiaTentativasDeSenha(t *testing.T) {
	f, s := montar(t, nil)
	n := &navegador{t: t, h: novaWeb(s.arq, s).rotas()}
	for range maxErrosSenha {
		n.espera(403, "POST", "/api/entrar", `{"usuario":"chefe","senha":"x"}`)
	}
	n.espera(429, "POST", "/api/entrar", `{"usuario":"CHEFE","senha":"certa"}`)
	if f.logins != maxErrosSenha {
		t.Fatal("passou do limite")
	}
}

func TestInstalacao(t *testing.T) {
	_, s := montar(t, nil)
	url := s.arq.Ler().Config.URL
	s.arq.Alterar(func(d *Dados) error { *d = Dados{}; return nil })
	w := novaWeb(s.arq, s)
	n := &navegador{t: t, h: w.rotas()}
	dados := `","url":"` + url + `/","app":"app","token":"tk","usuario":"novo","senha":"certa"}`
	n.espera(403, "POST", "/api/instalar", `{"codigo":"errado`+dados)
	n.espera(200, "POST", "/api/instalar", `{"codigo":"`+w.codigo+dados)
	d := s.arq.Ler()
	if d.Config.Aplicar || !d.Configurado || d.usuario("novo") == nil || !d.usuario("novo").Admin {
		t.Fatal("instalação incorreta")
	}
	n.espera(200, "GET", "/api/painel", "")
	n.espera(409, "POST", "/api/instalar", `{"codigo":"`+w.codigo+dados)
}

func TestAlterarComErroNaoMudaNada(t *testing.T) {
	_, s := montar(t, nil)
	antes := s.arq.Ler()
	err := s.arq.Alterar(func(d *Dados) error {
		d.Usuarios[0].Admin = false
		d.Regras[0].Auxiliares[0].Nome = "outro"
		d.Tratadas["1"] = 1
		return exigirAdmin(d)
	})
	if d := s.arq.Ler(); err == nil || d != antes || !d.Usuarios[0].Admin || d.Regras[0].Auxiliares[0].Nome != "Beto" || len(d.Tratadas) != 0 {
		t.Fatal("alteração recusada vazou para os dados atuais")
	}
}

func TestURL(t *testing.T) {
	for _, u := range []string{"http://a.b", "ftp://a.b", "a.b", "https://u:s@a.b", "https://a.b?x=1", ""} {
		if _, err := normalizarURL(u); err == nil {
			t.Errorf("aceitou %q", u)
		}
	}
	if u, err := normalizarURL(" https://a.b/ "); err != nil || u != "https://a.b" {
		t.Error(u, err)
	}
}

func TestDadosSobrevivemAoReinicio(t *testing.T) {
	_, s := montar(t, map[int]*osFalsa{10: {0, "ana", nil, nil}})
	consultar(t, s)
	b, err := abrirArquivo(s.arq.caminho)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Ler().Tratadas["10"]; !ok || len(b.Ler().Regras) != 1 {
		t.Fatal("dados perdidos")
	}
	if sobras, _ := filepath.Glob(filepath.Join(filepath.Dir(s.arq.caminho), ".tmp-*")); len(sobras) > 0 {
		t.Fatal("sobrou arquivo temporário")
	}
	os.WriteFile(s.arq.caminho, []byte("{"), 0o600)
	if _, err := abrirArquivo(s.arq.caminho); err == nil {
		t.Fatal("aceitou arquivo corrompido")
	}
}
