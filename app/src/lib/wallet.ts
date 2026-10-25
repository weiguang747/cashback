import type { Account, Money, Transaction, Transfer } from './api';
import { ACCOUNTS_KEY } from './accounts';
import { cachedKeys, updateCached } from './cache';
import { RECENT_TRANSACTIONS_KEY } from './transactions';

// The server's answer to a transfer already holds the new balance and the
// new transaction. This puts them in the shared cache, so Home is up to
// date when the user returns, without asking again. Only what the response
// states is written.

/** Applies a completed transfer's response. */
export function recordTransfer(transfer: Transfer) {
  setBalance('main', transfer.balance);
  addRecentTransaction(transfer.transaction);
}

function setBalance(kind: Account['kind'], balance: Money) {
  updateCached<Account[]>(ACCOUNTS_KEY, (accounts) =>
    accounts.map((a) => (a.kind === kind && a.balance.currency === balance.currency ? { ...a, balance } : a)),
  );
}

/** Puts a new main-account transaction at the top of every cached recent list. */
function addRecentTransaction(t: Transaction) {
  for (const key of cachedKeys(RECENT_TRANSACTIONS_KEY)) {
    const count = Number(key.slice(RECENT_TRANSACTIONS_KEY.length));
    updateCached<Transaction[]>(key, (list) => [t, ...list.filter((x) => x.id !== t.id)].slice(0, count));
  }
}
