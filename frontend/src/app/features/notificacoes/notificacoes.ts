import { Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { NotificacoesService } from '../services/notificacoes';

@Component({
  imports: [FormsModule],
  selector: 'app-notificacoes',
  styleUrl: './notificacoes.css',
  templateUrl: './notificacoes.html',
})
export class Notificacoes {
  private notificacoesService = inject(NotificacoesService);

  protected interessesAtualizados = signal(false);
  protected interesseCancelado = signal(false);
  protected erro = signal<string | null>(null);

  protected categoriaA = false;
  protected categoriaB = false;
  protected categoriaC = false;
  protected email: string = "";

  protected haPeloMenosUmaCategoriaSelecionada(): boolean {
    return this.categoriaA || this.categoriaB || this.categoriaC;
  }

  protected limparMensagens(): void {
    this.interessesAtualizados.set(false);
    this.interesseCancelado.set(false);
    this.erro.set(null);
  }

  protected atualizarInteresses(): void {
    this.limparMensagens();

    const categorias = [
      ...(this.categoriaA ? ['A'] : []),
      ...(this.categoriaB ? ['B'] : []),
      ...(this.categoriaC ? ['C'] : []),
    ];

    this.notificacoesService.registrarInteresse(this.email, categorias).subscribe({
      next: (ok) => {
        if (!ok) {
          this.erro.set('Não foi possível registrar o interesse.');
          return;
        }
        this.interessesAtualizados.set(true);
        this.notificacoesService.assinarPromocoes(categorias);
      },
      error: (err) => {
        console.error(err);
        this.erro.set(err?.message ?? 'Erro ao registrar interesse.');
      },
    });
  }

  protected cancelarInteresses(): void {
    this.limparMensagens();

    this.notificacoesService.cancelarInteresse(this.email).subscribe({
      next: (ok) => {
        if (!ok) {
          this.erro.set('Não foi possível cancelar o interesse.');
          return;
        }
        this.categoriaA = false;
        this.categoriaB = false;
        this.categoriaC = false;
        this.interesseCancelado.set(true);
        this.notificacoesService.desconectarPromocoes();
      },
      error: (err) => {
        console.error(err);
        this.erro.set(err?.message ?? 'Erro ao cancelar interesse.');
      },
    });
  }
}
