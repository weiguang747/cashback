import { Pressable, StyleSheet, View } from 'react-native';

import { Amount, Button, Spinner, Text } from '@/components';
import type { Money } from '@/lib/api';
import { colors, radii, spacing } from '@/theme';

type BalanceCardProps = {
  /** null while loading. */
  balance: Money | null;
  /** Shown in place of the balance when it couldn't be loaded. */
  error?: string | null;
  onRetry?: () => void;
  /** Opens the scanner to send money. */
  onSend: () => void;
  /** Shows the user's own QR code to receive money. */
  onReceive: () => void;
};

/** Dark hero card on Home: available balance, Send and Receive. */
export function BalanceCard({ balance, error, onRetry, onSend, onReceive }: BalanceCardProps) {
  return (
    <View style={styles.card}>
      <View style={styles.top}>
        <Text variant="bodySmall" color="onBrandMuted">
          Available balance
        </Text>
        {balance ? (
          <View style={styles.badge}>
            <Text variant="microStrong" color="onBrand" style={styles.badgeText}>
              {balance.currency}
            </Text>
          </View>
        ) : null}
      </View>

      {balance ? (
        <Amount money={balance} size="sm" color={colors.onBrand} currencyColor={colors.onBrandMuted} />
      ) : error ? (
        <Pressable accessibilityRole="button" onPress={onRetry} style={styles.status}>
          <Text variant="bodySmall" color="onBrand">
            {`Couldn’t load your balance. ${error}`}
          </Text>
          <Text variant="label" color="reward">
            Try again
          </Text>
        </Pressable>
      ) : (
        <View style={styles.status} accessibilityLabel="Loading balance">
          <Spinner color={colors.onBrandMuted} />
        </View>
      )}

      <View style={styles.actions}>
        <Button label="Send" icon="scan" variant="inverse" size="md" onPress={onSend} style={styles.action} />
        <Button label="Receive" icon="qr" variant="inverse" size="md" onPress={onReceive} style={styles.action} />
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  card: {
    padding: spacing.xxl,
    borderRadius: radii.hero,
    backgroundColor: colors.brand,
    gap: spacing.xl,
  },
  top: { flexDirection: 'row', justifyContent: 'space-between', alignItems: 'center' },
  badge: {
    paddingVertical: 6,
    paddingHorizontal: spacing.sm + 2,
    borderRadius: radii.pill,
    backgroundColor: colors.onBrandOverlayStrong,
  },
  badgeText: { letterSpacing: 0.5 },
  status: { minHeight: 44, justifyContent: 'center', gap: spacing.xs },
  actions: { flexDirection: 'row', gap: spacing.md },
  action: { flex: 1 },
});
