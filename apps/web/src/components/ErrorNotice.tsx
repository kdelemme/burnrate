import { isApiError } from '../api/client.ts';

/** Renders a failed query or mutation as a readable notice. */
export function ErrorNotice({ error, title }: { error: unknown; title?: string }) {
  const message = error instanceof Error ? error.message : 'Unexpected error.';
  const fields = isApiError(error) ? error.fieldErrors : [];
  return (
    <div role="alert" className="rounded-md border border-bad/40 bg-bad-tint px-4 py-3 text-bad">
      {title && <p className="font-semibold">{title}</p>}
      <p>{message}</p>
      {fields.length > 0 && (
        <ul className="mt-1 list-disc pl-5">
          {fields.map((f, i) => (
            <li key={i}>
              <code className="font-mono text-[12px]">{f.field}</code>: {f.message}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
