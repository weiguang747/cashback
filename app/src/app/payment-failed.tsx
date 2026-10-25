import { router, useLocalSearchParams } from 'expo-router';
import { StyleSheet, View } from 'react-native';

import { Amount, Button, Notice, ResultHero, Screen } from '@/components';
import { colors, spacing } from '@/theme';

// `insufficient` and `declined` (e.g. the wallet can't receive this
// currency; the server's message says why) are definite refusals. `error`
// covers unknown outcomes (timeouts, lost connections, server errors): the
// transfer may have gone through, so the screen must not promise that no
// money moved.
const copy = {
  insufficient: {
    title: 'Transfer failed',
    message: "You don't have enough balance for this transfer. Please enter a smaller amount.",
    notice: 'No money has left your account.',
  },
  declined: {
    title: 'Transfer failed',
    message: 'This transfer couldn’t be made.',
    notice: 'No money has left your account.',
  },
  error: {
    title: 'Transfer not confirmed',
    message: "We couldn't confirm your transfer. Please check your connection and try again.",
    notice: 'If this transfer went through, trying again won’t send it twice.',
  },
} as const;

export default function PaymentFailedScreen() {
  const {
    amount,
    currency,
    walletId,
    reason,
    message,
    key,
  } = useLocalSearchParams<{
    amount: string;
    currency: string;
    walletId?: string;
    reason?: keyof typeof copy;
    /** The server's explanation of a decline. */
    message?: string;
    /** Idempotency-Key to reuse when the outcome is unknown. */
    key?: string;
  }>();
  const declined = reason === 'insufficient' || reason === 'declined';
  const text = copy[reason ?? 'error'] ?? copy.error;

  return (
    <Screen>
      <ResultHero
        status="error"
        title={text.title}
        figure={<Amount money={{ value: amount, currency }} size="md" color={colors.textMuted} strikethrough={declined} />}
        message={reason === 'declined' && message ? message : text.message}
      />

      <View style={styles.bottom}>
        <Notice icon="shield" variant="surface" iconColor={colors.positive}>
          {text.notice}
        </Notice>
        <Button
          label="Try again"
          style={styles.cta}
          onPress={() => router.replace({ pathname: '/pay', params: { walletId, amount, currency, ...(key ? { key } : {}) } })}
        />
        <Button label="Back to home" variant="secondary" onPress={() => router.dismissTo('/home')} />
      </View>
    </Screen>
  );
}

const styles = StyleSheet.create({
  bottom: { gap: spacing.sm + 2 },
  cta: { marginTop: spacing.lg },
});
