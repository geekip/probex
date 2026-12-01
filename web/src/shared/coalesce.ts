// Keep the latest request in a short window and serialize work already sent.
export function coalesce<T>(
  delay: number,
  perform: (value: T) => Promise<boolean>,
) {
  type Batch = {
    value: T;
    done: Promise<void>;
    resolve: () => void;
    reject: (error: unknown) => void;
  };
  let pending: Batch | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let running = false;

  function cancel() {
    clearTimeout(timer);
    timer = undefined;
    pending?.resolve();
    pending = undefined;
  }
  async function flush() {
    timer = undefined;
    const batch = pending;
    if (!batch) return;
    pending = undefined;
    running = true;
    try {
      if (!(await perform(batch.value))) cancel();
      batch.resolve();
    } catch (failure) {
      cancel();
      batch.reject(failure);
    } finally {
      running = false;
      if (pending) timer = setTimeout(flush, delay);
    }
  }
  function request(value: T, immediate = false) {
    if (!pending) {
      let resolve!: () => void;
      let reject!: (error: unknown) => void;
      const done = new Promise<void>((yes, no) => {
        resolve = yes;
        reject = no;
      });
      pending = { value, done, resolve, reject };
    } else pending.value = value;
    const done = pending.done;
    if (!running) {
      if (immediate) {
        clearTimeout(timer);
        void flush();
      } else if (timer === undefined) timer = setTimeout(flush, delay);
    }
    return done;
  }
  return { request, cancel };
}
