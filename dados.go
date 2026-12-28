package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	intervaloMin    = 10
	intervaloMax    = 24 * 60 * 60
	intervaloPadrao = 60
	maxHistorico    = 200
	maxTentativas   = 5
	guardarTratadas = 365 * 24 * time.Hour
)

type Config struct {
	URL       string `json:"url"`
	App       string `json:"app"`
	Token     string `json:"token"`
	Intervalo int    `json:"intervalo"` // segundos
	Aplicar   bool   `json:"aplicar"`   // false = simulação: só mostra o que faria
	// Período de agendamento das OS (AAAA-MM-DD, inclusive). De vazio = todas; Ate vazio = sem data final.
	De  string `json:"de,omitempty"`
	Ate string `json:"ate,omitempty"`
}

// noPeriodo recebe o dia do agendamento; vazio é OS sem agendamento.
func (c Config) noPeriodo(dia string) bool {
	return c.De == "" || dia >= c.De && (c.Ate == "" || dia <= c.Ate)
}

// Regra: OS deste responsável recebe estes auxiliares. Há no máximo uma por responsável.
type Regra struct {
	Responsavel Tecnico   `json:"responsavel"`
	Auxiliares  []Tecnico `json:"auxiliares"`
}

type Usuario struct {
	Usuario string `json:"usuario"`
	Admin   bool   `json:"admin"`
}

type Evento struct {
	Quando      time.Time `json:"quando"`
	OS          string    `json:"os"`
	Responsavel string    `json:"responsavel"`
	Auxiliares  []string  `json:"auxiliares"`
	Erro        string    `json:"erro,omitempty"`
}

type Falha struct {
	Responsavel string `json:"responsavel"` // ID do técnico responsável na primeira tentativa
	Tentativas  int    `json:"tentativas"`
}

type Dados struct {
	Configurado bool             `json:"configurado"`
	Config      Config           `json:"config"`
	Regras      []Regra          `json:"regras"`
	Usuarios    []Usuario        `json:"usuarios"`
	Pedidos     []string         `json:"pedidos"`  // entraram com senha válida, mas ainda não foram liberados
	Tratadas    map[string]int64 `json:"tratadas"` // ID da OS -> quando foi tratada
	Falhas      map[string]Falha `json:"falhas"`
	Historico   []Evento         `json:"historico"` // mais recente primeiro
}

func (d *Dados) usuario(nome string) *Usuario {
	for i := range d.Usuarios {
		if strings.EqualFold(d.Usuarios[i].Usuario, nome) {
			return &d.Usuarios[i]
		}
	}
	return nil
}

func (d *Dados) regra(responsavel string) *Regra {
	for i := range d.Regras {
		if string(d.Regras[i].Responsavel.ID) == responsavel {
			return &d.Regras[i]
		}
	}
	return nil
}

func (d *Dados) registrar(e Evento) {
	d.Historico = append([]Evento{e}, d.Historico...)
	if len(d.Historico) > maxHistorico {
		d.Historico = d.Historico[:maxHistorico]
	}
}

// Arquivo guarda tudo em um único JSON. Os dados em memória só mudam depois de gravados no disco.
type Arquivo struct {
	mu      sync.RWMutex
	caminho string
	atual   *Dados // nunca é modificado: Alterar troca por uma cópia nova
}

func abrirArquivo(caminho string) (*Arquivo, error) {
	a := &Arquivo{caminho: caminho}
	b, err := os.ReadFile(caminho)
	if errors.Is(err, fs.ErrNotExist) {
		b, err = json.Marshal(Dados{Config: Config{Intervalo: intervaloPadrao}})
	}
	if err != nil {
		return nil, err
	}
	if a.atual, err = decodificar(b); err != nil {
		return nil, fmt.Errorf("%s está corrompido: %w", caminho, err)
	}
	return a, nil
}

func decodificar(b []byte) (*Dados, error) {
	d := new(Dados)
	if err := json.Unmarshal(b, d); err != nil {
		return nil, err
	}
	if d.Tratadas == nil {
		d.Tratadas = map[string]int64{}
	}
	if d.Falhas == nil {
		d.Falhas = map[string]Falha{}
	}
	return d, nil
}

// Ler devolve os dados atuais, só para leitura. Para mudar algo, use Alterar.
func (a *Arquivo) Ler() *Dados {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.atual
}

// Alterar grava o resultado de f. Se f ou a gravação falhar, nada muda.
func (a *Arquivo) Alterar(f func(*Dados) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, err := json.Marshal(a.atual)
	if err != nil {
		return err
	}
	d, err := decodificar(b)
	if err != nil {
		return err
	}
	if err := f(d); err != nil {
		return err
	}
	b, err = json.Marshal(d)
	if err != nil {
		return err
	}
	if err := gravar(a.caminho, b); err != nil {
		return fmt.Errorf("não foi possível gravar os dados: %w", err)
	}
	a.atual, err = decodificar(b) // relê para igualar ao que está no disco
	return err
}

func gravar(caminho string, b []byte) error {
	// CreateTemp já cria com permissão 0600; o arquivo contém o token.
	t, err := os.CreateTemp(filepath.Dir(caminho), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	_, err = t.Write(b)
	if err == nil {
		err = t.Sync()
	}
	if e := t.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(t.Name(), caminho)
}
