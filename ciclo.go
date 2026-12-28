package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	lote             = 20
	validadeTecnicos = 10 * time.Minute
)

// Previsao é uma OS que receberia auxiliares (mostrada no modo simulação).
type Previsao struct {
	OS          string   `json:"os"`
	Responsavel string   `json:"responsavel"`
	Auxiliares  []string `json:"auxiliares"`
	Dia         string   `json:"dia"` // agendamento
	ids         []string
	respID      string
}

type Situacao struct {
	Ultima     time.Time  `json:"ultima"`
	Erro       string     `json:"erro"`
	Abertas    int        `json:"abertas"`
	Previstas  int        `json:"previstas"`
	Previsoes  []Previsao `json:"previsoes"`
	Avisos     []string   `json:"avisos"`
	Consultado bool       `json:"consultado"`
}

type Sincronizador struct {
	arq     *Arquivo
	acordar chan struct{}

	mu         sync.Mutex
	situacao   Situacao
	tecnicos   []Tecnico
	tecnicosEm time.Time
}

func novoSincronizador(a *Arquivo) *Sincronizador {
	return &Sincronizador{arq: a, acordar: make(chan struct{}, 1)}
}

// Agora pede uma consulta imediata.
func (s *Sincronizador) Agora() {
	select {
	case s.acordar <- struct{}{}:
	default:
	}
}

func (s *Sincronizador) Rodar(ctx context.Context) {
	for ctx.Err() == nil {
		d := s.arq.Ler()
		if d.Configurado {
			s.umCiclo(ctx)
		}
		t := time.NewTimer(time.Duration(max(d.Config.Intervalo, intervaloMin)) * time.Second)
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-s.acordar:
		}
		t.Stop()
	}
}

func (s *Sincronizador) umCiclo(ctx context.Context) {
	sit, err := s.executar(ctx)
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if s.situacao.Erro != err.Error() {
			log.Printf("consulta falhou: %v", err)
		}
		s.situacao.Erro = err.Error()
		s.situacao.Ultima = time.Now()
		return
	}
	if s.situacao.Erro != "" {
		log.Print("consulta voltou ao normal")
	}
	s.situacao = sit
}

func (s *Sincronizador) Situacao() Situacao {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.situacao
}

// Tecnicos usa a última lista por alguns minutos para não consultar o SGP à toa.
func (s *Sincronizador) Tecnicos(ctx context.Context) ([]Tecnico, error) {
	s.mu.Lock()
	lista, em := s.tecnicos, s.tecnicosEm
	s.mu.Unlock()
	if len(lista) > 0 && time.Since(em) < validadeTecnicos {
		return lista, nil
	}
	lista, err := novoSGP(s.arq.Ler().Config).Tecnicos(ctx)
	if err != nil {
		return nil, err
	}
	s.guardarTecnicos(lista)
	return lista, nil
}

func (s *Sincronizador) guardarTecnicos(lista []Tecnico) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tecnicos, s.tecnicosEm = lista, time.Now()
}

func chave(s texto) string { return strings.ToLower(strings.Join(strings.Fields(string(s)), " ")) }

// identificar converte o texto que vem na OS (usuário ou nome) em IDs de técnico. O usuário é único
// e tem preferência; mais de um ID significa que há nomes repetidos.
func identificar(tecnicos []Tecnico, valor texto) []string {
	k := chave(valor)
	if k == "" {
		return nil
	}
	var porNome []string
	for _, t := range tecnicos {
		if chave(t.Username) == k {
			return []string{string(t.ID)}
		}
		if chave(t.Nome) == k {
			porNome = append(porNome, string(t.ID))
		}
	}
	return porNome
}

func temAuxiliar(tecnicos []Tecnico, o OS, id string) bool {
	return slices.ContainsFunc(o.Auxiliares, func(a texto) bool {
		return slices.Equal(identificar(tecnicos, a), []string{id})
	})
}

// planejar decide o que fazer, sem acessar a rede nem alterar nada.
// prontas são as OS que passam a contar como tratadas sem precisar de alteração.
func planejar(d *Dados, tecnicos []Tecnico, abertas map[string]OS) (fazer []Previsao, prontas, avisos []string) {
	existe := map[string]bool{}
	for _, t := range tecnicos {
		existe[string(t.ID)] = true
	}
	for _, r := range d.Regras {
		for _, t := range append([]Tecnico{r.Responsavel}, r.Auxiliares...) {
			if !existe[string(t.ID)] {
				avisos = append(avisos, fmt.Sprintf("%s está na regra de %s, mas não aparece mais na lista de técnicos do SGP.", t.rotulo(), r.Responsavel.rotulo()))
			}
		}
	}
	semData := 0
	for id, o := range abertas {
		if _, ok := d.Tratadas[id]; ok {
			continue // cada OS é tratada uma única vez
		}
		ids := identificar(tecnicos, o.Responsavel)
		falha, tentou := d.Falhas[id]
		if tentou && !slices.Equal(ids, []string{falha.Responsavel}) {
			prontas = append(prontas, id) // o responsável mudou depois que começamos: não mexer mais
			continue
		}
		if falha.Tentativas >= maxTentativas {
			continue
		}
		if len(ids) > 1 {
			if slices.ContainsFunc(ids, func(i string) bool { return d.regra(i) != nil }) {
				aviso := fmt.Sprintf("Há mais de um técnico chamado %s no SGP. As OS dele não são alteradas porque não dá para saber de quem são.", o.Responsavel)
				if !slices.Contains(avisos, aviso) {
					avisos = append(avisos, aviso)
				}
			}
			continue
		}
		if len(ids) == 0 {
			continue
		}
		r := d.regra(ids[0])
		if r == nil {
			continue
		}
		if !d.Config.noPeriodo(o.dia()) { // não conta como tratada: pode ser reagendada para dentro do período
			if o.Agendamento != "" && o.dia() == "" {
				semData++
			}
			continue
		}
		p := Previsao{OS: id, Dia: o.dia(), Responsavel: r.Responsavel.rotulo(), respID: ids[0]}
		for _, a := range r.Auxiliares {
			if existe[string(a.ID)] && !temAuxiliar(tecnicos, o, string(a.ID)) {
				p.ids = append(p.ids, string(a.ID))
				p.Auxiliares = append(p.Auxiliares, a.rotulo())
			}
		}
		if len(p.ids) == 0 {
			prontas = append(prontas, id)
			continue
		}
		fazer = append(fazer, p)
	}
	if semData > 0 {
		avisos = append(avisos, fmt.Sprintf("%d OS ficaram de fora do período porque a data de agendamento veio em formato desconhecido.", semData))
	}
	numero := func(s string) int { n, _ := strconv.Atoi(s); return n }
	slices.SortFunc(fazer, func(a, b Previsao) int { return numero(b.OS) - numero(a.OS) }) // novas primeiro
	return fazer, prontas, avisos
}

func (s *Sincronizador) executar(ctx context.Context) (Situacao, error) {
	d := s.arq.Ler()
	sgp := novoSGP(d.Config)
	tecnicos, err := s.Tecnicos(ctx)
	if err != nil {
		return Situacao{}, err
	}
	abertas, err := sgp.Abertas(ctx)
	if err != nil {
		return Situacao{}, err
	}
	falhouAgora := map[string]bool{} // só tenta de novo na próxima consulta
	for {
		d = s.arq.Ler()
		fazer, prontas, avisos := planejar(d, tecnicos, abertas)
		sit := Situacao{Ultima: time.Now(), Consultado: true, Abertas: len(abertas), Avisos: avisos}
		// URL ou token trocados no meio da consulta: a próxima já usa os novos.
		if !d.Config.Aplicar || !d.Configurado || d.Config.URL != sgp.cfg.URL || d.Config.Token != sgp.cfg.Token {
			sit.Previstas = len(fazer)
			sit.Previsoes = fazer[:min(len(fazer), 100)]
			return sit, nil
		}
		fazer = slices.DeleteFunc(fazer, func(p Previsao) bool { return falhouAgora[p.OS] })
		fazer = fazer[:min(len(fazer), lote)]

		erros := map[string]error{}
		var feitas []Previsao
		var parou error
	envio:
		for _, p := range fazer {
			if !s.aindaVale(p) {
				break // o painel mudou: refaz o plano com as regras atuais
			}
			for _, tecnico := range p.ids {
				if err := sgp.AdicionarAuxiliar(ctx, p.OS, tecnico); err != nil {
					var h erroHTTP
					if !errors.As(err, &h) || h.status == 401 || h.status == 403 || h.status >= 502 {
						parou = err // problema geral, não desta OS
						break envio
					}
					erros[p.OS] = err
				}
			}
			feitas = append(feitas, p)
		}
		if len(feitas) > 0 && parou == nil {
			// O SGP pode responder "alterada" sem alterar. Relê para confirmar.
			if abertas, err = sgp.Abertas(ctx); err != nil {
				return Situacao{}, err
			}
		}
		if parou != nil {
			return Situacao{}, parou // as já enviadas serão conferidas na próxima consulta
		}
		if len(prontas) > 0 || len(feitas) > 0 {
			err = s.arq.Alterar(func(d *Dados) error {
				agora := time.Now()
				for _, id := range prontas {
					d.Tratadas[id] = agora.Unix()
					delete(d.Falhas, id)
				}
				for _, p := range feitas {
					e := Evento{Quando: agora, OS: p.OS, Responsavel: p.Responsavel, Auxiliares: p.Auxiliares}
					erro := erros[p.OS]
					o, aberta := abertas[p.OS]
					if aberta {
						falta := slices.ContainsFunc(p.ids, func(id string) bool { return !temAuxiliar(tecnicos, o, id) })
						if !falta {
							erro = nil
						} else if erro == nil {
							erro = errors.New("o SGP aceitou a alteração, mas o auxiliar não apareceu na OS")
						}
					}
					if erro == nil {
						d.Tratadas[p.OS] = agora.Unix()
						delete(d.Falhas, p.OS)
						d.registrar(e)
						log.Printf("OS %s: %d auxiliar(es) adicionado(s)", p.OS, len(p.ids))
						continue
					}
					falhouAgora[p.OS] = true
					n := d.Falhas[p.OS].Tentativas + 1
					d.Falhas[p.OS] = Falha{p.respID, n}
					e.Erro = fmt.Sprintf("%v (tentativa %d de %d)", erro, n, maxTentativas)
					d.registrar(e)
					log.Printf("OS %s: %s", p.OS, e.Erro)
				}
				for id, em := range d.Tratadas {
					if _, aberta := abertas[id]; !aberta && agora.Sub(time.Unix(em, 0)) > guardarTratadas {
						delete(d.Tratadas, id)
					}
				}
				for id := range d.Falhas {
					if _, aberta := abertas[id]; !aberta {
						delete(d.Falhas, id)
					}
				}
				return nil
			})
			if err != nil {
				return Situacao{}, err
			}
		}
		if len(fazer) == 0 {
			return sit, nil
		}
	}
}

// aindaVale confere se, durante a consulta, ninguém desligou o sistema nem mudou a regra.
func (s *Sincronizador) aindaVale(p Previsao) bool {
	d := s.arq.Ler()
	r := d.regra(p.respID)
	if !d.Configurado || !d.Config.Aplicar || r == nil || !d.Config.noPeriodo(p.Dia) {
		return false
	}
	for _, id := range p.ids {
		if !slices.ContainsFunc(r.Auxiliares, func(t Tecnico) bool { return string(t.ID) == id }) {
			return false
		}
	}
	return true
}
