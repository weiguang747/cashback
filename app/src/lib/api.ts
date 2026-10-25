import { clearUser, getUser } from './session';

/**
 * Client for the cashback server. Set EXPO_PUBLIC_API_URL in `.env` to point
 * somewhere other than localhost (see `.env.example`).
 */
export const API_URL = process.env.EXPO_PUBLIC_API_URL ?? 'http://localhost:8080';

/** `walletId` is the public id others pay this user by (their QR code); `id` is the private sign-in id. */
export type User = { id: string; email: string; name: string; walletId: string };
export type SignInResponse = { user: User };

/** Signs in with the email of an existing user. Demo only: there is no password. */
export function signIn(email: string): Promise<SignInResponse> {
  return post<SignInResponse>('/v1/auth/sign-in', { email });
}

/**
 * An exact amount. `value` is a decimal string in major units ("-35000.00"),
 * never a JS number, so large amounts and decimals keep full precision.
 */
export type Money = {
  value: string;
  /** ISO 4217 code, e.g. "IDR". */
  currency: string;
};

export type TransactionKind = 'in' | 'out';

export type Transaction = {
  id: string;
  name: string;
  /** e.g. "Transfer", "Top up" */
  description: string;
  /** Negative for money out. */
  amount: Money;
  kind: TransactionKind;
  /** ISO 8601 timestamp in UTC; show it in the device's time zone. */
  createdAt: string;
};

/**
 * Lists come a page at a time, newest first. `limit` is the page size
 * (server default 20, at most 100). Pass a page's `nextCursor` as `cursor`
 * to get the next one; it is null on the last page.
 */
export type PageOptions = { limit?: number; cursor?: string | null; signal?: AbortSignal };

export type TransactionPage = { transactions: Transaction[]; nextCursor: string | null };

/**
 * One page of main account transactions. `kind` and `q` (text in the name,
 * case-insensitive) filter on the server, so paging covers every match.
 */
export function getTransactions(
  opts: PageOptions & { kind?: TransactionKind; q?: string } = {},
): Promise<TransactionPage> {
  const query = queryString({ limit: opts.limit, cursor: opts.cursor, kind: opts.kind, q: opts.q });
  return request<TransactionPage>(`/v1/transactions${query}`, { signal: opts.signal });
}

export type Account = {
  id: string;
  kind: 'main';
  balance: Money;
};

/** The signed-in user's accounts, main first. */
export async function getAccounts(opts: { signal?: AbortSignal } = {}): Promise<Account[]> {
  const data = await request<{ accounts: Account[] }>('/v1/accounts', { signal: opts.signal });
  return data.accounts;
}

/** Another user as the API shows them: a name and a wallet ID, never their private id. */
export type Payee = { name: string; walletId: string };

/** Who owns this wallet ID; `recipient_not_found` (404) if no one. */
export async function lookupUser(walletId: string, opts: { signal?: AbortSignal } = {}): Promise<Payee> {
  const data = await request<{ user: Payee }>(`/v1/users/lookup${queryString({ walletId })}`, { signal: opts.signal });
  return data.user;
}

export type TransferInput = { recipientWalletId: string; amount: Money };

export type Transfer = {
  /** The sender's side: money out, named after the recipient. */
  transaction: Transaction;
  /** Main account balance after sending. */
  balance: Money;
  recipient: Payee;
};

/** "?a=1&b=x" from the params that are set; "" when none are. */
function queryString(params: Record<string, string | number | null | undefined>): string {
  const parts = Object.entries(params)
    .filter(([, v]) => v !== undefined && v !== null && v !== '')
    .map(([k, v]) => `${k}=${encodeURIComponent(String(v))}`);
  return parts.length ? `?${parts.join('&')}` : '';
}

/**
 * Sends money from the main account to another user. `idempotencyKey` must
 * be a fresh UUID per transfer, reused when retrying it: the server then
 * returns the first result instead of sending again.
 */
export async function createTransfer(input: TransferInput, idempotencyKey: string): Promise<Transfer> {
  const data = await withRetry(() =>
    post<{ transfer: Transfer }>('/v1/transfers', input, { 'Idempotency-Key': idempotencyKey }),
  );
  return data.transfer;
}

/**
 * A failed request. `status` is 0 when the server couldn't be reached (then
 * `code` is "timeout" if it stopped responding), otherwise `code` is the
 * server's machine-readable reason, e.g. "insufficient_funds".
 * `requestId` finds the request in the server logs.
 */
export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly code?: string,
    readonly requestId?: string,
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

// Development builds only. Logs method, path, status, code and request id:
// never bodies or headers, which carry user data and the user id.
function logFailure(method: string, path: string, e: ApiError) {
  if (!__DEV__) return;
  console.warn(`[api] ${method} ${path.split('?')[0]} failed: ${e.status || 'network'} ${e.code ?? ''} (request ${e.requestId ?? 'none'})`);
}

/**
 * Money-moving requests retry by themselves, with the same Idempotency-Key,
 * when the failure is likely brief: the server was busy or unreachable, or
 * is still processing the key. Waits use exponential backoff with full
 * jitter, so phones that failed together don't all retry together and keep
 * an overloaded server overloaded.
 *
 * Not retried: our own timeout (the user has already waited TIMEOUT_MS, so
 * the failure screen offers a retry instead), 500s (likely a bug, not load)
 * and every definite answer such as insufficient_funds.
 */
const RETRY = { attempts: 3, baseMs: 500, capMs: 4_000 };

function isRetryable(e: unknown): boolean {
  if (!(e instanceof ApiError)) return false;
  if (e.status === 0) return e.code !== 'timeout';
  if (e.status === 409) return e.code === 'in_progress';
  return e.status === 502 || e.status === 503 || e.status === 504;
}

/** A random wait between 0 and min(cap, base · 2^retry). */
function backoffMs(retry: number, random: () => number = Math.random): number {
  return Math.floor(random() * Math.min(RETRY.capMs, RETRY.baseMs * 2 ** retry));
}

async function withRetry<T>(send: () => Promise<T>): Promise<T> {
  for (let retry = 0; ; retry++) {
    try {
      return await send();
    } catch (e) {
      if (retry + 1 >= RETRY.attempts || !isRetryable(e)) throw e;
      await new Promise((resolve) => setTimeout(resolve, backoffMs(retry)));
    }
  }
}

function post<T>(path: string, body: unknown, headers: Record<string, string> = {}): Promise<T> {
  return request<T>(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...headers },
    body: JSON.stringify(body),
  });
}

/**
 * How long to wait for a response. Without a limit a stalled server leaves
 * "Processing…" on screen indefinitely. A timed-out transfer may still
 * complete on the server, so callers treat `timeout` as an unknown outcome
 * and retry with the same Idempotency-Key.
 */
const TIMEOUT_MS = 15_000;

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  // Demo stand-in for auth: the server trusts this header (see requireUser).
  const user = getUser();
  const headers = new Headers(init.headers);
  if (user) headers.set('X-User-ID', user.id);

  // One signal for both the caller's cancel (e.g. leaving a screen) and the timeout.
  const caller = init.signal;
  const controller = new AbortController();
  const cancel = () => controller.abort();
  if (caller?.aborted) cancel();
  caller?.addEventListener('abort', cancel);
  let timedOut = false;
  const timer = setTimeout(() => {
    timedOut = true;
    cancel();
  }, TIMEOUT_MS);

  const method = init.method ?? 'GET';
  let res: Response;
  let data: unknown;
  try {
    res = await fetch(`${API_URL}${path}`, { ...init, headers, signal: controller.signal });
    // A body that isn't JSON is fine (the status still counts); an abort while reading it isn't.
    data = await res.json().catch((e: unknown) => {
      if (controller.signal.aborted) throw e;
      return null;
    });
  } catch (e) {
    if (!timedOut && e instanceof Error && e.name === 'AbortError') throw e;
    const err = timedOut
      ? new ApiError('The server took too long to respond. Please try again.', 0, 'timeout')
      : new ApiError("Can't reach the server. Check your connection and try again.", 0);
    logFailure(method, path, err);
    throw err;
  } finally {
    clearTimeout(timer);
    caller?.removeEventListener('abort', cancel);
  }

  // A saved session can outlive its user (e.g. the database was re-seeded).
  // Signing out sends the app back to the sign-in screen.
  if (res.status === 401 && user) clearUser();
  if (!res.ok) {
    const body = data as { error?: string; code?: string } | null;
    const err = new ApiError(
      body?.error ?? 'Something went wrong. Please try again.',
      res.status,
      body?.code,
      res.headers.get('X-Request-ID') ?? undefined,
    );
    logFailure(method, path, err);
    throw err;
  }
  return data as T;
}
