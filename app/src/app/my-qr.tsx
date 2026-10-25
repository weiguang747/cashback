import { Share, StyleSheet, View } from 'react-native';
import QRCode from 'react-native-qrcode-svg';

import { Button, Notice, Screen, ScreenHeader, Text } from '@/components';
import { formatWalletId, qrPayload } from '@/lib/payee';
import { useUser } from '@/lib/session';
import { colors, radii, spacing } from '@/theme';

/** The signed-in user's QR code and wallet ID, for others to scan or type to pay them. */
export default function MyQrScreen() {
  const user = useUser();
  if (!user) return null;
  const walletId = formatWalletId(user.walletId);

  const share = () =>
    Share.share({ message: `Send me money on Cashback wallet: my wallet ID is ${walletId} (${user.name}).` }).catch(() => {});

  return (
    <Screen>
      <ScreenHeader title="My QR" backLabel="Back to home" />

      <View style={styles.body}>
        <View style={styles.card}>
          <Text variant="headline" align="center">
            {user.name}
          </Text>
          <View style={styles.code} accessible accessibilityLabel={`QR code for wallet ID ${walletId}`}>
            <QRCode value={qrPayload(user.walletId)} size={220} color={colors.text} backgroundColor={colors.surface} ecl="M" />
          </View>
          <View style={styles.id}>
            <Text variant="micro" color="textMuted" align="center">
              Wallet ID
            </Text>
            <Text variant="numeric" align="center" selectable>
              {walletId}
            </Text>
          </View>
        </View>
        <Notice icon="info">Others scan this code or type your wallet ID to send you money.</Notice>
      </View>

      <Button label="Share wallet ID" icon="share" variant="secondary" onPress={share} />
    </Screen>
  );
}

const styles = StyleSheet.create({
  body: { flex: 1, justifyContent: 'center', gap: spacing.xl },
  card: {
    alignItems: 'center',
    gap: spacing.xl,
    padding: spacing.xxl,
    borderRadius: radii.card,
    backgroundColor: colors.surface,
    borderWidth: 1,
    borderColor: colors.divider,
  },
  code: { padding: spacing.sm, backgroundColor: colors.surface },
  id: { gap: spacing.xxs },
});
