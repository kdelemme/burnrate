import { useEffect, useRef, type ReactNode } from 'react';

/**
 * In-page confirmation step for destructive or expensive actions (no native
 * dialogs). Focus moves to Cancel when it opens; Escape cancels.
 */
export function ConfirmPanel({
  title,
  children,
  confirmLabel,
  pendingLabel,
  tone = 'danger',
  pending,
  error,
  onConfirm,
  onCancel,
}: {
  title: string;
  children: ReactNode;
  confirmLabel: string;
  pendingLabel: string;
  tone?: 'danger' | 'primary';
  pending: boolean;
  error?: string | null;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const cancelRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    cancelRef.current?.focus();
  }, []);

  const border =
    tone === 'danger' ? 'border-bad/40 bg-bad-tint/50' : 'border-accent/30 bg-accent-tint/60';
  return (
    <section
      role="alertdialog"
      aria-labelledby="confirm-title"
      aria-describedby="confirm-body"
      className={`rounded-md border px-4 py-3 ${border}`}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && !pending) onCancel();
      }}
    >
      <h2 id="confirm-title" className="font-semibold">
        {title}
      </h2>
      <div id="confirm-body" className="mt-1 max-w-3xl text-ink-2">
        {children}
      </div>
      {error && (
        <p role="alert" className="mt-2 font-medium text-bad">
          {error}
        </p>
      )}
      <div className="mt-3 flex gap-2">
        <button
          type="button"
          className={`btn ${tone === 'danger' ? 'btn-danger' : 'btn-primary'}`}
          disabled={pending}
          onClick={onConfirm}
        >
          {pending ? pendingLabel : confirmLabel}
        </button>
        <button ref={cancelRef} type="button" className="btn" disabled={pending} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </section>
  );
}
