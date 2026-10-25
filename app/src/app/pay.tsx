import * as Crypto from 'expo-crypto';
import { Redirect, router, useLocalSearchParams } from 'expo-router';
import { useEffect, useRef, useState } from 'react';
import { StyleSheet, View } from 'react-native';

import { Amount, Button, Keypad, Pill, Screen, ScreenHeader, Spinner, Text, Tile, applyKey } from '@/components';
import { useAccounts } from '@/lib/accounts';
import { ApiError, createTransfer, lookupUser, type Payee } from '@/lib/api';
import { compareMoney, formatMoney, wholeUnits } from '@/lib/format';
import { formatWalletId, parsePayee } from '@/lib/payee';
import { recordTransfer } from '@/lib/wallet';
import { colors, radii, spacing, type AmountSize } from '@/theme';

/** Codes for a transfer the server refused outright: nothing moved, and retrying won't help. */
const DECLINED = new Set(['insufficient_funds', 'recipient_not_found', 'self_transfer', 'unsupported_currency']);

/** Enter an amount and send it from the main balance to the scanned wallet. */
export default function PayScreen() {
  // `key` comes back from the failure screen so "Try again" retries the
  // same transfer instead of starting a new one.
  const params = useLocalSearchParams<{ walletId?: string; amount?: string; currency?: string; key?: string }>();
  const walletId = parsePayee(params.walletId ?? '');
  const { main, error } = useAccounts();

  // Who the wallet belongs to, so the user sees the name before sending.
  const [payee, setPayee] = useState<{ walletId: string; payee: Payee | null; error: string | null } | null>(null);
  useEffect(() => {
    if (!walletId) return;
    const controller = new AbortController();
    lookupUser(walletId, { signal: controller.signal }).then(
      (p) => setPayee({ walletId, payee: p, error: null }),
      (e: unknown) => {
        if (controller.signal.aborted) return;
        const message =
          e instanceof ApiError && e.code === 'recipient_not_found'
            ? 'No wallet has this ID. Check it and try again.'
            : e instanceof ApiError
              ? e.message
              : 'Couldn’t look up this wallet.';
        setPayee({ walletId, payee: null, error: message });
      },
    );
    return () => controller.abort();
  }, [walletId]);
  const recipient = payee?.walletId === walletId ? payee : null;
  // Pay in the main account's currency. A retry from the failure screen
  // already knows it, so the amount shows before the balance loads.
  const currency = main?.balance.currency ?? params.currency;

  const [amount, setAmount] = useState(params.amount ?? '');
  const [processing, setProcessing] = useState(false);
  // One Idempotency-Key per payment. Retrying the same amount reuses it, so
  // a retry after a timeout can never charge twice; a new amount gets a new key.
  const attempt = useRef(params.key && params.amount ? { key: params.key, amount: params.amount } : null);

  const empty = Number(amount || '0') === 0;
  const money = currency ? wholeUnits(amount, currency) : null;
  // Only a hint for the user; the server enforces the real check.
  const overBalance = main && money ? compareMoney(money, main.balance) > 0 : false;
  const blocked = empty || overBalance || !main || !recipient?.payee;

  const size: AmountSize = amount.length > 9 ? 'sm' : amount.length > 6 ? 'lg' : 'xl';
  const figureColor = empty ? colors.textPlaceholder : overBalance ? colors.danger : colors.text;

  if (!walletId) return <Redirect href="/scan" />;

  const pay = async () => {
    if (blocked || processing || !money || !recipient?.payee) return;
    if (attempt.current?.amount !== amount) attempt.current = { key: Crypto.randomUUID(), amount };
    const { key } = attempt.current;

    setProcessing(true);
    try {
      const transfer = await createTransfer({ recipientWalletId: walletId, amount: money }, key);
      recordTransfer(transfer);
      const { transaction, recipient: to } = transfer;
      router.replace({
        pathname: '/payment-success',
        params: {
          recipientName: to.name,
          recipientWalletId: to.walletId,
          // The server's record of the transfer; it's money out, so drop the sign.
          amount: transaction.amount.value.replace(/^-/, ''),
          currency: transaction.amount.currency,
          transactionId: transaction.id,
          createdAt: transaction.createdAt,
        },
      });
    } catch (e) {
      const shared = { walletId, amount, currency: money.currency };
      if (e instanceof ApiError && e.code && DECLINED.has(e.code)) {
        // A definite decline: the next attempt is a new transfer.
        router.replace({
          pathname: '/payment-failed',
          params: { ...shared, reason: e.code === 'insufficient_funds' ? 'insufficient' : 'declined', message: e.message },
        });
      } else {
        // The outcome may be unknown (e.g. a timeout), so retry with the same key.
        router.replace({ pathname: '/payment-failed', params: { ...shared, reason: 'error', key } });
      }
    }
  };

  return (
    <Screen>
      <ScreenHeader title="Send money" backLabel="Back to scan" />

      <View style={styles.payee}>
        <Tile tone="positive" size={40} radius={radii.sm} label={recipient?.payee?.name ?? walletId} />
        <View style={styles.payeeText}>
          <Text variant="micro" color="textMuted">
            Sending to
          </Text>
          {recipient?.payee ? (
            <Text variant="bodyStrong">{recipient.payee.name}</Text>
          ) : recipient?.error ? (
            <Text variant="bodySmall" color="danger">
              {recipient.error}
            </Text>
          ) : (
            <Spinner color={colors.textMuted} />
          )}
        </View>
        <Text variant="micro" color="textMuted">
          {formatWalletId(walletId)}
        </Text>
      </View>

      <View style={styles.entry}>
        <Text variant="bodySmall" color="textMuted">
          Enter amount
        </Text>
        <View accessibilityLiveRegion="polite">
          {money ? <Amount money={money} size={size} color={figureColor} /> : null}
        </View>
        {!main ? (
          <Pill tone={error ? 'danger' : undefined}>{error ? `Couldn’t load your balance. ${error}` : 'Loading balance…'}</Pill>
        ) : overBalance ? (
          <Pill tone="danger" icon="alert">
            {`Amount exceeds your balance of ${formatMoney(main.balance)}`}
          </Pill>
        ) : (
          <Pill>{`Balance ${formatMoney(main.balance)}`}</Pill>
        )}
      </View>

      <Keypad disabled={processing} onPress={(k) => setAmount((a) => applyKey(a, k))} />

      <Button
        label={processing ? 'Processing…' : money ? `Send ${formatMoney(money)}` : 'Send'}
        loading={processing}
        disabled={blocked}
        onPress={pay}
        style={styles.cta}
      />
    </Screen>
  );
}

const styles = StyleSheet.create({
  payee: {
    marginTop: spacing.xl,
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.md,
    paddingVertical: spacing.md,
    paddingHorizontal: spacing.md + 2,
    borderRadius: radii.xl,
    backgroundColor: colors.surface,
    borderWidth: 1,
    borderColor: colors.divider,
  },
  payeeText: { flex: 1, gap: 1 },
  entry: { flex: 1, alignItems: 'center', justifyContent: 'center', gap: spacing.md + 2 },
  cta: { marginTop: spacing.lg },
});
