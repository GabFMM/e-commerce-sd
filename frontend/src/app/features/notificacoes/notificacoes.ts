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

  protected categoriaA = false;
  protected categoriaB = false;
  protected categoriaC = false;
  protected email: string = "";

  protected haPeloMenosUmaCategoriaSelecionada(): boolean {
    return this.categoriaA || this.categoriaB || this.categoriaC;
  }

  protected atualizarInteresses(): void {
    const categorias = [
      ...(this.categoriaA ? ['A'] : []),
      ...(this.categoriaB ? ['B'] : []),
      ...(this.categoriaC ? ['C'] : []),
    ];

    this.notificacoesService.registrarInteresse(this.email, categorias).subscribe({
      next: () => {
        this.interessesAtualizados.set(true);
        this.notificacoesService.assinarPromocoes(categorias);
      },
      error: (err) => {
        console.error(err);
      },
    });
  }

  protected cancelarInteresses(): void {
    this.notificacoesService.cancelarInteresse(this.email).subscribe({
      next: () => {
        this.interessesAtualizados.set(false);
        this.notificacoesService.desconectarPromocoes();
      },
      error: (err) => {
        console.error(err);
      },
    });
  }
}
