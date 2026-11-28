// A settings section with no server route yet, on the real build: its title and one plain line. No sample rows, no mock call.
export function NotYet({ title }: { title: string }) {
  return (
    <>
      <h2 className="set-title">{title}</h2>
      <p className="muted">Not available yet. This comes in a later update.</p>
    </>
  );
}
