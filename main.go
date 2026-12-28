package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	comando := ""
	if len(os.Args) > 1 {
		comando = os.Args[1]
	}
	if comando == "saude" {
		c := http.Client{Timeout: 5 * time.Second}
		r, err := c.Get("http://127.0.0.1:5556/saude")
		if err != nil || r.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	pasta := os.Getenv("DADOS")
	if pasta == "" {
		pasta = "/dados"
	}
	arq, err := abrirArquivo(filepath.Join(pasta, "dados.json"))
	if err != nil {
		log.Fatal(err)
	}
	if comando == "reconfigurar" {
		if err := arq.Alterar(func(d *Dados) error { d.Configurado = false; return nil }); err != nil {
			log.Fatal(err)
		}
		log.Print("Pronto. Inicie o sistema e use o novo código de instalação que aparece no log. As regras foram mantidas.")
		return
	}
	ctx, parar := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer parar()
	sinc := novoSincronizador(arq)
	w := novaWeb(arq, sinc)
	if !arq.Ler().Configurado {
		log.Printf("Primeiro acesso: abra o painel e informe o código de instalação %s", w.codigo)
	}
	endereco := os.Getenv("ESCUTAR")
	if endereco == "" {
		endereco = ":5556"
	}
	srv := &http.Server{Addr: endereco, Handler: w.rotas(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 3 * time.Minute, IdleTimeout: 2 * time.Minute}
	fim := make(chan struct{})
	go func() { sinc.Rodar(ctx); close(fim) }()
	go func() {
		<-ctx.Done()
		c, cancelar := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelar()
		_ = srv.Shutdown(c)
	}()
	log.Printf("painel em %s", endereco)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
	<-fim
}
