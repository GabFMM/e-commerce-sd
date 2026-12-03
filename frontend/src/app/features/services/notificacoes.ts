import { inject, Service } from '@angular/core';
import { Apollo, gql } from 'apollo-angular';
import { map, Observable, Subscription } from 'rxjs';
import { ToastService } from './toast';

export interface InteresseRequest {
  email: string;
  categorias: string[];
  acao: string;
}

export interface PromocaoGerada {
  produto: string;
  desconto: number;
  categoria: string;
}

@Service()
export class NotificacoesService {
  private apollo = inject(Apollo);
  private toastService = inject(ToastService);
  private promocaoSub?: Subscription;

  public registrarInteresse(email: string, categorias: string[]): Observable<boolean> {
    return this.apollo
      .mutate<{ registrarInteresse: boolean }>({
        mutation: gql`
          mutation RegistrarInteresse($email: String!, $categorias: [String!]!) {
            registrarInteresse(email: $email, categorias: $categorias)
          }
        `,
        variables: { email, categorias },
      })
      .pipe(map(({ data }) => Boolean(data?.registrarInteresse)));
  }

  public cancelarInteresse(email: string): Observable<boolean> {
    return this.apollo
      .mutate<{ cancelarInteresse: boolean }>({
        mutation: gql`
          mutation CancelarInteresse($email: String!) {
            cancelarInteresse(email: $email)
          }
        `,
        variables: { email },
      })
      .pipe(map(({ data }) => Boolean(data?.cancelarInteresse)));
  }

  public atualizarInteresses(interesseRequest: InteresseRequest): Observable<boolean> {
    if (interesseRequest.acao === 'CANCELAR') {
      return this.cancelarInteresse(interesseRequest.email);
    }
    return this.registrarInteresse(interesseRequest.email, interesseRequest.categorias);
  }

  public assinarPromocoes(categorias: string[]): void {
    this.desconectarPromocoes();

    this.promocaoSub = this.apollo
      .subscribe<{ promocaoGerada: PromocaoGerada }>({
        query: gql`
          subscription PromocaoGerada($categorias: [String!]!) {
            promocaoGerada(categorias: $categorias) {
              produto
              desconto
              categoria
            }
          }
        `,
        variables: { categorias },
      })
      .subscribe({
        next: ({ data, error }) => {
          if (error) {
            console.error('Erro GraphQL na assinatura de promoções:', error);
            return;
          }

          const promocao = data?.promocaoGerada;
          if (!promocao) {
            return;
          }

          this.toastService.exibir(
            {
              tipo: 'promocao',
              titulo: `Promoção (Categoria ${promocao.categoria})`,
              mensagem: `${promocao.produto} com ${promocao.desconto}% de desconto!`,
            },
            8000
          );
        },
        error: (erro) => {
          console.error('Erro na conexão WebSocket (promocaoGerada):', erro);
        },
      });
  }

  public desconectarPromocoes(): void {
    this.promocaoSub?.unsubscribe();
    this.promocaoSub = undefined;
  }
}
