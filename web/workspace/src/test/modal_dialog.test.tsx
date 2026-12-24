import { fireEvent, render, screen } from '@testing-library/react';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { ModalDialog } from '../components/ModalDialog';

function Stacked({ onOuter, onInner }: { onOuter: () => void; onInner: () => void }) {
  const [inner, setInner] = useState(false);
  return (
    <ModalDialog label="Outer" onDismiss={onOuter}>
      <button type="button" onClick={() => setInner(true)}>
        Open inner
      </button>
      {inner && (
        <ModalDialog
          label="Inner"
          onDismiss={() => {
            onInner();
            setInner(false);
          }}
        >
          <input aria-label="Inner field" data-autofocus />
        </ModalDialog>
      )}
    </ModalDialog>
  );
}

describe('ModalDialog', () => {
  it('never starts on a control that did not ask for focus', () => {
    render(
      <ModalDialog label="Details" onDismiss={vi.fn()}>
        <input type="checkbox" aria-label="Allow for Aura" />
      </ModalDialog>,
    );

    expect(screen.getByRole('checkbox')).not.toHaveFocus();
    expect(screen.getByRole('dialog', { name: 'Details' }).firstElementChild).toHaveFocus();
  });

  it('starts on the field marked for focus', () => {
    render(
      <ModalDialog label="Add" onDismiss={vi.fn()}>
        <button type="button">Close</button>
        <input aria-label="Name" data-autofocus />
      </ModalDialog>,
    );

    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveFocus();
  });

  it('keeps Tab inside the dialog', () => {
    render(
      <ModalDialog label="Add" onDismiss={vi.fn()}>
        <button type="button">First</button>
        <button type="button">Last</button>
      </ModalDialog>,
    );

    screen.getByRole('button', { name: 'Last' }).focus();
    fireEvent.keyDown(document, { key: 'Tab' });
    expect(screen.getByRole('button', { name: 'First' })).toHaveFocus();

    fireEvent.keyDown(document, { key: 'Tab', shiftKey: true });
    expect(screen.getByRole('button', { name: 'Last' })).toHaveFocus();
  });

  it('closes only the top dialog on Escape and returns focus to its opener', () => {
    const onOuter = vi.fn();
    const onInner = vi.fn();
    render(<Stacked onOuter={onOuter} onInner={onInner} />);
    const opener = screen.getByRole('button', { name: 'Open inner' });
    opener.focus();
    fireEvent.click(opener);

    fireEvent.keyDown(document, { key: 'Escape' });

    expect(onInner).toHaveBeenCalledTimes(1);
    expect(onOuter).not.toHaveBeenCalled();
    expect(opener).toHaveFocus();
  });
});
