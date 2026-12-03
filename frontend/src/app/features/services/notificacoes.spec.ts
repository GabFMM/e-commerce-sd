import { TestBed } from '@angular/core/testing';
import { Apollo } from 'apollo-angular';
import { of, Subject } from 'rxjs';
import { vi } from 'vitest';
import { NotificacoesService } from './notificacoes';
import { ToastService } from './toast';

describe('NotificacoesService', () => {
  let apollo: { mutate: ReturnType<typeof vi.fn>; subscribe: ReturnType<typeof vi.fn> };
  let eventos: Subject<unknown>;
  let servico: NotificacoesService;

  beforeEach(() => {
    eventos = new Subject();
    apollo = { mutate: vi.fn(), subscribe: vi.fn(() => eventos.asObservable()) };
    TestBed.configureTestingModule({ providers: [{ provide: Apollo, useValue: apollo }] });
    servico = TestBed.inject(NotificacoesService);
  });

  it('registrarInteresse envia a mutation com email e categorias', () => {
    apollo.mutate.mockReturnValue(of({ data: { registrarInteresse: true } }));
    let resultado: boolean | undefined;

    servico.registrarInteresse('a@b.com', ['A', 'C']).subscribe(r => (resultado = r));

    expect(apollo.mutate.mock.calls[0][0].variables).toEqual({ email: 'a@b.com', categorias: ['A', 'C'] });
    expect(resultado).toBe(true);
  });

  it('cancelarInteresse envia a mutation só com o email', () => {
    apollo.mutate.mockReturnValue(of({ data: { cancelarInteresse: true } }));
    let resultado: boolean | undefined;

    servico.cancelarInteresse('a@b.com').subscribe(r => (resultado = r));

    expect(apollo.mutate.mock.calls[0][0].variables).toEqual({ email: 'a@b.com' });
    expect(resultado).toBe(true);
  });

  it('assinarPromocoes passa as categorias para a subscription', () => {
    servico.assinarPromocoes(['A', 'B']);

    expect(apollo.subscribe.mock.calls[0][0].variables).toEqual({ categorias: ['A', 'B'] });
  });

  it('exibe um toast do tipo promocao quando chega uma promoção', () => {
    const toasts = TestBed.inject(ToastService);
    servico.assinarPromocoes(['A']);

    eventos.next({ data: { promocaoGerada: { produto: 'Mouse', desconto: 25, categoria: 'A' } } });

    const toast = toasts.toasts()[0];
    expect(toast.tipo).toBe('promocao');
    expect(toast.titulo).toContain('Categoria A');
    expect(toast.mensagem).toContain('Mouse');
    expect(toast.mensagem).toContain('25%');
  });

  it('desconectarPromocoes encerra a subscription (para de receber toasts)', () => {
    const toasts = TestBed.inject(ToastService);
    servico.assinarPromocoes(['A']);

    servico.desconectarPromocoes();
    eventos.next({ data: { promocaoGerada: { produto: 'Mouse', desconto: 25, categoria: 'A' } } });

    expect(eventos.observed).toBe(false);
    expect(toasts.toasts()).toHaveLength(0);
  });

  it('assinar de novo encerra a anterior (sem toasts duplicados)', () => {
    const primeira = new Subject<unknown>();
    const segunda = new Subject<unknown>();
    apollo.subscribe
      .mockReturnValueOnce(primeira.asObservable())
      .mockReturnValueOnce(segunda.asObservable());

    servico.assinarPromocoes(['A']);
    servico.assinarPromocoes(['B']);

    expect(primeira.observed).toBe(false);
    expect(segunda.observed).toBe(true);
  });
});
