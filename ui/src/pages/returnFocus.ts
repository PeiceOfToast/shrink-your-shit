// The job whose panel was just closed: the list focuses its row when it comes back. In memory only, so a reload focuses nothing.
let jobToFocus: string | null = null;

export function rememberJobToFocus(id: string): void {
  jobToFocus = id;
}

// Returns the remembered job id once, then forgets it.
export function takeJobToFocus(): string | null {
  const id = jobToFocus;
  jobToFocus = null;
  return id;
}
