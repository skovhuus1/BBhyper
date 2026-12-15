const chunkBytes = 4 * 2 ** 20;

type State<T> = { size: number; offset: number; result?: T };
type Transfer<T> = {
  size: number;
  signal: AbortSignal;
  begin: () => Promise<State<T>>;
  append: (start: number, end: number) => Promise<State<T>>;
  finish: () => Promise<State<T>>;
  retryable: (error: unknown) => boolean;
  invalid: () => Error;
  progress: (offset: number, phase: "sending" | "verifying" | "reconnecting") => void;
};

function delay(signal: AbortSignal, ms: number) {
  return new Promise<void>((resolve, reject) => {
    signal.throwIfAborted();
    const abort = () => {
      clearTimeout(timer);
      reject(signal.reason);
    };
    const timer = setTimeout(() => {
      signal.removeEventListener("abort", abort);
      resolve();
    }, ms);
    signal.addEventListener("abort", abort, { once: true });
  });
}

// Never replay a write blindly. The same begin request returns the durable
// offset or the existing publication receipt, even if the last response was lost.
export async function transferISO<T>(io: Transfer<T>, sleep = delay): Promise<T> {
  const { signal, size } = io;
  let offset = 0;
  let retries = 0;
  const validate = (state: State<T>) => {
    if (!state || state.size !== size || !Number.isSafeInteger(state.offset) || state.offset < offset ||
        state.offset > size || (state.offset !== size && (state.offset % chunkBytes !== 0 || state.result))) {
      throw io.invalid();
    }
  };
  for (;;) {
    signal.throwIfAborted();
    try {
      let state = await io.begin();
      validate(state);
      offset = state.offset;
      io.progress(offset, "sending");
      while (offset < size) {
        signal.throwIfAborted();
        const end = Math.min(size, offset + chunkBytes);
        state = await io.append(offset, end);
        validate(state);
        if (state.offset !== end) throw io.invalid();
        offset = end;
        io.progress(offset, "sending");
      }
      signal.throwIfAborted();
      if (!state.result) {
        io.progress(size, "verifying");
        state = await io.finish();
        validate(state);
      }
      if (!state.result) throw io.invalid();
      return state.result;
    } catch (error) {
      if (signal.aborted || retries === 3 || !io.retryable(error)) throw error;
      io.progress(offset, "reconnecting");
      await sleep(signal, 1000 * 2 ** retries++);
    }
  }
}
