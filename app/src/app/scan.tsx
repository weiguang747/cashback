import { CameraView, useCameraPermissions, type BarcodeScanningResult } from 'expo-camera';
import { router } from 'expo-router';
import { useRef, useState } from 'react';
import { KeyboardAvoidingView, Platform, StyleSheet, View } from 'react-native';

import { Button, Icon, Notice, Screen, ScreenHeader, Text, TextField } from '@/components';
import { parsePayee } from '@/lib/payee';
import { useUser } from '@/lib/session';
import { colors, radii, spacing } from '@/theme';

/**
 * Who to send money to: scan their QR code (from My QR), or type their
 * wallet ID. Sits between Home and Pay. Typing works everywhere, including
 * a simulator with no camera.
 */
export default function ScanScreen() {
  const user = useUser();
  const [permission, requestPermission] = useCameraPermissions();
  const [typed, setTyped] = useState('');
  const [problem, setProblem] = useState<string | null>(null);
  // The camera reports the same code many times a second; act on it once.
  const handled = useRef(false);

  const open = (walletId: string) => {
    if (walletId === user?.walletId) {
      setProblem('That’s your own wallet. Scan or enter someone else’s ID.');
      return;
    }
    handled.current = true;
    router.push({ pathname: '/pay', params: { walletId } });
    // Coming back to this screen can scan again.
    setTimeout(() => (handled.current = false), 1_000);
  };

  const onScanned = ({ data }: BarcodeScanningResult) => {
    if (handled.current) return;
    const walletId = parsePayee(data);
    if (walletId) open(walletId);
    else setProblem('This QR code isn’t a wallet. Ask them to open My QR in the app.');
  };

  const typedId = parsePayee(typed);

  return (
    <Screen>
      <KeyboardAvoidingView style={styles.fill} behavior={Platform.OS === 'ios' ? 'padding' : undefined}>
        <ScreenHeader title="Send money" backLabel="Back to home" />

        <View style={styles.viewfinder}>
          {permission?.granted ? (
            <CameraView
              style={StyleSheet.absoluteFill}
              facing="back"
              barcodeScannerSettings={{ barcodeTypes: ['qr'] }}
              onBarcodeScanned={onScanned}
            />
          ) : (
            <View style={styles.noCamera}>
              <Icon name="scan" size={36} color={colors.onBrandMuted} />
              <Text variant="bodySmall" color="onBrand" align="center">
                {permission && !permission.canAskAgain
                  ? 'Camera access is off. Turn it on in Settings, or enter a wallet ID below.'
                  : 'Scan the QR code on their My QR screen.'}
              </Text>
              {permission?.canAskAgain !== false ? (
                <Button
                  label="Use camera"
                  variant="inverse"
                  size="sm"
                  block={false}
                  onPress={requestPermission}
                  style={styles.centered}
                />
              ) : null}
            </View>
          )}
        </View>

        <View style={styles.manual}>
          {problem ? <Notice icon="alert">{problem}</Notice> : null}
          <TextField
            label="Or enter a wallet ID"
            placeholder="8123 4567 89"
            value={typed}
            onChangeText={(t) => {
              setTyped(t);
              setProblem(null);
            }}
            keyboardType="number-pad"
            returnKeyType="next"
            valid={!!typedId}
            onSubmitEditing={() => typedId && open(typedId)}
          />
          <Button label="Continue" disabled={!typedId} onPress={() => typedId && open(typedId)} />
        </View>
      </KeyboardAvoidingView>
    </Screen>
  );
}

const styles = StyleSheet.create({
  fill: { flex: 1 },
  viewfinder: {
    marginTop: spacing.xl,
    flex: 1,
    minHeight: 220,
    borderRadius: radii.card,
    overflow: 'hidden',
    backgroundColor: colors.brand,
  },
  noCamera: { flex: 1, alignItems: 'center', justifyContent: 'center', gap: spacing.md, padding: spacing.xxl },
  centered: { alignSelf: 'center' },
  manual: { marginTop: spacing.xl, gap: spacing.md },
});
