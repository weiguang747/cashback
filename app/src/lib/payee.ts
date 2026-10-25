/**
 * Wallet IDs: the public, 10-digit id each user is paid by. The QR code
 * on My QR encodes one as `cashback-wallet:<id>`; the scanner also accepts
 * a bare id, as typed or read out ("8123 4567 89"). Never the user's
 * private `id`, which is the demo sign-in credential.
 */

const SCHEME = 'cashback-wallet:';
const WALLET_ID = /^[0-9]{10}$/;

/** What My QR shows for this wallet ID. */
export function qrPayload(walletId: string): string {
  return SCHEME + walletId;
}

/** The wallet ID in a scanned QR code or typed text, or null if there isn't one. */
export function parsePayee(text: string): string | null {
  let id = text.trim();
  if (id.toLowerCase().startsWith(SCHEME)) id = id.slice(SCHEME.length);
  id = id.replace(/[\s-]/g, '');
  return WALLET_ID.test(id) ? id : null;
}

/** "8123 4567 89": easier to read out and type. */
export function formatWalletId(walletId: string): string {
  return walletId.replace(/^(\d{4})(\d{4})(\d{2})$/, '$1 $2 $3');
}
