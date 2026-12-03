import { ComponentFixture, TestBed } from '@angular/core/testing';
import { of } from 'rxjs';
import { vi } from 'vitest';
import { Notificacoes } from './notificacoes';
import { NotificacoesService } from '../services/notificacoes';

describe('Notificacoes', () => {
  let fixture: ComponentFixture<Notificacoes>;
  let servico: {
    registrarInteresse: ReturnType<typeof vi.fn>;
    cancelarInteresse: ReturnType<typeof vi.fn>;
    assinarPromocoes: ReturnType<typeof vi.fn>;
    desconectarPromocoes: ReturnType<typeof vi.fn>;
  };

  const html = () => fixture.nativeElement as HTMLElement;
  const botao = (classe: string) => html().querySelector<HTMLButtonElement>(classe)!;

  async function digitarEmail(email: string) {
    const input = html().querySelector<HTMLInputElement>('#email')!;
    input.value = email;
    input.dispatchEvent(new Event('input'));
    await fixture.whenStable();
  }

  async function marcar(indice: number) {
    html().querySelectorAll<HTMLInputElement>('.categoria input')[indice].click();
    await fixture.whenStable();
  }

  beforeEach(async () => {
    servico = {
      registrarInteresse: vi.fn(() => of(true)),
      cancelarInteresse: vi.fn(() => of(true)),
      assinarPromocoes: vi.fn(),
      desconectarPromocoes: vi.fn(),
    };

    await TestBed.configureTestingModule({
      imports: [Notificacoes],
      providers: [{ provide: NotificacoesService, useValue: servico }],
    }).compileComponents();

    fixture = TestBed.createComponent(Notificacoes);
    await fixture.whenStable();
  });

  it('cancelar fica desabilitado sem e-mail e habilitado com e-mail', async () => {
    expect(botao('.cancelar').disabled).toBe(true);

    await digitarEmail('a@b.com');

    expect(botao('.cancelar').disabled).toBe(false);
  });

  it('cancelar chama a mutation, encerra a subscription e mostra a mensagem', async () => {
    await digitarEmail('a@b.com');

    botao('.cancelar').click();
    await fixture.whenStable();

    expect(servico.cancelarInteresse).toHaveBeenCalledWith('a@b.com');
    expect(servico.desconectarPromocoes).toHaveBeenCalled();
    expect(html().textContent).toContain('Interesse cancelado');
  });

  it('cancelar desmarca as categorias', async () => {
    await marcar(0);
    await digitarEmail('a@b.com');

    botao('.cancelar').click();
    await fixture.whenStable();

    expect(html().querySelector('.categoria input:checked')).toBeNull();
  });

  it('mostra erro e mantém a subscription quando o cancelamento falha', async () => {
    servico.cancelarInteresse.mockReturnValue(of(false));
    await digitarEmail('a@b.com');

    botao('.cancelar').click();
    await fixture.whenStable();

    expect(html().querySelector('[role=alert]')?.textContent).toContain('Não foi possível cancelar');
    expect(servico.desconectarPromocoes).not.toHaveBeenCalled();
  });

  it('enviar só habilita com e-mail e ao menos uma categoria; registra e assina', async () => {
    await digitarEmail('a@b.com');
    expect(botao('.acoes button:not(.cancelar)').disabled).toBe(true);

    await marcar(1);
    expect(botao('.acoes button:not(.cancelar)').disabled).toBe(false);

    botao('.acoes button:not(.cancelar)').click();
    await fixture.whenStable();

    expect(servico.registrarInteresse).toHaveBeenCalledWith('a@b.com', ['B']);
    expect(servico.assinarPromocoes).toHaveBeenCalledWith(['B']);
    expect(html().textContent).toContain('Interesses atualizados!');
  });
});
