<script lang="ts">
  import { onMount } from 'svelte';
  import { Switch } from 'bits-ui';
  import { rpc } from '@/shared/rpc';
  import { t } from '@/shared/settings.svelte';
  import { useNotice } from '@/shared/notice';
  import Feedback from '@/shared/components/Feedback.svelte';
  import SecurityDialog, { type SecurityAction } from './SecurityDialog.svelte';

  const id = $props.id();
  const notify = useNotice();
  type SecurityStatus = {
    twoFactor: boolean;
    protected: boolean;
    passwordManaged: boolean;
  };
  let status = $state<SecurityStatus>();
  let action = $state<SecurityAction>();
  let preparing = $state(false);
  let error = $state('');

  onMount(async () => {
    try {
      status = await rpc<SecurityStatus>('security.get');
    } catch (failure) {
      error = (failure as Error).message;
    }
  });

  async function changeTwoFactor(enabled: boolean) {
    error = '';
    if (!enabled) {
      action = { kind: 'disable' };
      return;
    }
    preparing = true;
    try {
      const binding = await rpc<{ key: string; uri: string }>(
        'security.2fa.setup',
      );
      const { QRCode } = await import('../../../vendor/qrcode-svg.js');
      const qr = new QRCode({ content: binding.uri });
      action = { kind: 'enable', key: binding.key, modules: qr.qrcode.modules };
    } catch (failure) {
      error = (failure as Error).message;
    } finally {
      preparing = false;
    }
  }

  function complete() {
    if (status && (action?.kind === 'enable' || action?.kind === 'disable'))
      status.twoFactor = action.kind === 'enable';
    notify(t('changesSaved'), 'success');
  }
</script>

<div class="setting-row">
  <span>{t('password')}</span>
  <button
    type="button"
    class="quiet-button"
    disabled={!status?.protected || !status.passwordManaged}
    onclick={() => (action = { kind: 'password' })}
  >
    {t('securityChangePassword')}
  </button>
</div>
<div class="setting-row">
  <span {id}>{t('securityTwoFactor')}</span>
  <Switch.Root
    class="ui-switch"
    aria-labelledby={id}
    disabled={!status?.protected || preparing}
    bind:checked={
      () => status?.twoFactor ?? false,
      (enabled) => void changeTwoFactor(enabled)
    }
  >
    <Switch.Thumb class="ui-switch-thumb" />
  </Switch.Root>
</div>
{#if status && !status.protected}
  <Feedback
    message={t('securityTransportRequired')}
    tone="info"
    placement="field"
  />
{:else if status && !status.passwordManaged}
  <Feedback
    message={t('securityExternalPassword')}
    tone="info"
    placement="field"
  />
{/if}
<Feedback message={error} />
{#if action}
  <SecurityDialog
    {action}
    oncomplete={complete}
    onclose={() => (action = undefined)}
  />
{/if}
