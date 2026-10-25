import { router, useLocalSearchParams } from 'expo-router';
import { StyleSheet, View } from 'react-native';

import { Amount, Button, DetailList, ResultHero, Screen } from '@/components';
import { formatWalletId } from '@/lib/payee';
import { dateTimeLabel } from '@/lib/transactions';
import { colors, spacing } from '@/theme';

export default function PaymentSuccessScreen() {
  const {
    amount,
    currency,
    recipientName = '',
    recipientWalletId = '',
    transactionId = '',
    createdAt,
  } = useLocalSearchParams<{
    amount: string;
    currency: string;
    recipientName?: string;
    recipientWalletId?: string;
    transactionId?: string;
    createdAt?: string;
  }>();

  return (
    <Screen>
      <ResultHero
        status="success"
        title="Money sent"
        figure={<Amount money={{ value: amount, currency }} size="md" currencyColor={colors.textMuted} />}
        message={`${recipientName} has received your money.`}
      />

      <View style={styles.bottom}>
        <DetailList
          items={[
            { label: 'Sent to', value: recipientName },
            { label: 'Wallet ID', value: formatWalletId(recipientWalletId), numeric: true },
            { label: 'Date', value: createdAt ? dateTimeLabel(new Date(createdAt)) : '' },
            { label: 'Sent from', value: 'Main balance' },
            { label: 'Reference', value: transactionId.slice(0, 8).toUpperCase(), numeric: true },
          ]}
        />
        <Button label="Done" onPress={() => router.dismissTo('/home')} style={styles.cta} />
      </View>
    </Screen>
  );
}

const styles = StyleSheet.create({
  bottom: { gap: spacing.md },
  cta: { marginTop: spacing.md },
});
