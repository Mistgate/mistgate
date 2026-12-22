/** Work that only this page can finish (one call after another): while it runs, closing or reloading the tab asks first. */
export async function holdTab<T>(work: () => Promise<T>): Promise<T> {
  const ask = (e: BeforeUnloadEvent) => e.preventDefault();
  window.addEventListener("beforeunload", ask);
  try {
    return await work();
  } finally {
    window.removeEventListener("beforeunload", ask);
  }
}
