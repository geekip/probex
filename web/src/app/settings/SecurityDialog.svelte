<script module lang="ts">
  export type SecurityAction =
    | { kind: 'password' | 'disable' }
    | { kind: 'enable'; key: string; modules: boolean[][] }
    | { kind: 'login'; challenge: string };
</script>

<script lang="ts">
  import { Dialog } from 'bits-ui';
  import { Copy } from '@lucide/svelte';
  import copyText from 'clipboard-copy';
  import { api, ApiError } from '@/shared/api';
  import { rpc } from '@/shared/rpc';
  import { formFields } from '@/shared/form-fields.svelte';
  import { useNotice } from '@/shared/notice';
  import { t, type Message } from '@/shared/settings.svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import PendingLabel from '@/shared/components/PendingLabel.svelte';

  let {
    action,
    onclose,
    oncomplete,
  }: {
    action: SecurityAction;
    onclose: () => void;
    oncomplete: () => void | Promise<void>;
  } = $props();
  const id = $props.id();
  const fields = formFields();
  const notify = useNotice();
  const labels = {
    password: ['securityChangePassword', 'securityPasswordDescription', 'save'],
    enable: ['securityBind', 'securityBindDescription', 'securityEnable'],
    disable: ['securityDisable', 'securityDisableDescription', 'close'],
    login: ['securityTwoFactor', 'securitySignInDescription', 'securityVerify'],
  } satisfies Record<SecurityAction['kind'], [Message, Message, Message]>;
  let currentPassword = $state('');
  let newPassword = $state('');
  let repeatedPassword = $state('');
  let code = $state('');
  let busy = $state(false);
  let error = $state('');

  function drawQR(canvas: HTMLCanvasElement, modules: boolean[][]) {
    const scale = 4;
    const quietZone = scale * 4;
    const size = modules.length * scale + quietZone * 2;
    canvas.width = canvas.height = size;
    const ctx = canvas.getContext('2d')!;
    ctx.fillStyle = '#fff';
    ctx.fillRect(0, 0, size, size);
    ctx.fillStyle = '#000';
    modules.forEach((row, y) => {
      row.forEach((dark, x) => {
        if (dark)
          ctx.fillRect(
            quietZone + x * scale,
            quietZone + y * scale,
            scale,
            scale,
          );
      });
    });
  }

  async function copyKey(key: string) {
    try {
      await copyText(key);
      notify(t('copied'), 'success');
    } catch {
      error = t('securityCopyError');
    }
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (busy) return;
    error = '';
    const form = event.currentTarget as HTMLFormElement;
    if (!fields.validate(form)) {
      if (fields.message(id + '-code') && code)
        fields.set(id + '-code', t('securityCodeFormat'));
      return;
    }
    if (action.kind === 'password' && newPassword !== repeatedPassword) {
      fields.set(id + '-repeat', t('securityPasswordMismatch'));
      document.getElementById(id + '-repeat')?.focus();
      return;
    }
    busy = true;
    try {
      if (action.kind === 'password') {
        await rpc('security.password.update', {
          params: { currentPassword, newPassword },
        });
      } else if (action.kind === 'login') {
        await api('login', {
          method: 'POST',
          body: JSON.stringify({ challenge: action.challenge, code }),
        });
      } else if (action.kind === 'enable') {
        await rpc('security.2fa.enable', { params: { currentPassword, code } });
      } else {
        await rpc('security.2fa.disable', {
          params: { currentPassword, code },
        });
      }
      await oncomplete();
      onclose();
    } catch (failure) {
      const request = failure as ApiError;
      switch (request.code) {
        case 'invalid_current_password':
          fields.set(id + '-current', t('securityInvalidCurrentPassword'));
          break;
        case 'new_password_required':
          fields.set(id + '-new', t('securityNewPasswordRequired'));
          break;
        case 'invalid_2fa_code':
          fields.set(id + '-code', t('securityInvalidCode'));
          break;
        case 'login_challenge_expired':
          error = t('securityChallengeExpired');
          break;
        default:
          error = request.message;
      }
    } finally {
      busy = false;
    }
  }
</script>

{#snippet passwordField(
  field: string,
  label: Message,
  value: string,
  update: (value: string) => void,
  autocomplete: 'current-password' | 'new-password',
)}
  {@const fieldID = id + '-' + field}
  <div class="form-field">
    <label for={fieldID}>{t(label)}</label>
    <input
      id={fieldID}
      type="password"
      {autocomplete}
      {value}
      required
      disabled={busy}
      {...fields.attrs(fieldID)}
      oninput={(event) => update(event.currentTarget.value)}
    />
    <Feedback
      id={fieldID + '-feedback'}
      message={fields.message(fieldID)}
      placement="field"
    />
  </div>
{/snippet}

<Dialog.Root
  open
  onOpenChange={(value) => {
    if (!value) onclose();
  }}
>
  <Dialog.Portal>
    <Dialog.Overlay class="dialog-overlay security-overlay" />
    <Dialog.Content
      class="join-dialog security-dialog"
      aria-busy={busy}
      onEscapeKeydown={(event) => {
        if (busy) event.preventDefault();
      }}
      onInteractOutside={(event) => {
        if (busy) event.preventDefault();
      }}
    >
      <div class="dialog-heading">
        <div>
          <Dialog.Title class="dialog-title">
            {t(labels[action.kind][0])}
          </Dialog.Title>
          <Dialog.Description class="dialog-description">
            {t(labels[action.kind][1])}
          </Dialog.Description>
        </div>
      </div>
      <form
        class="join-content"
        novalidate
        oninput={fields.clearInput}
        onsubmit={submit}
      >
        {#if action.kind !== 'login'}
          {@render passwordField(
            'current',
            'securityCurrentPassword',
            currentPassword,
            (value) => (currentPassword = value),
            'current-password',
          )}
        {/if}
        {#if action.kind === 'password'}
          {@render passwordField(
            'new',
            'securityNewPassword',
            newPassword,
            (value) => (newPassword = value),
            'new-password',
          )}
          {@render passwordField(
            'repeat',
            'securityRepeatPassword',
            repeatedPassword,
            (value) => (repeatedPassword = value),
            'new-password',
          )}
        {:else}
          {#if action.kind === 'enable'}
            {@const binding = action}
            <div class="security-binding">
              <canvas
                aria-label={t('securityQRCode')}
                use:drawQR={binding.modules}
              ></canvas>
              <div class="form-field">
                <label for={id + '-key'}>{t('securitySetupKey')}</label>
                <div class="security-key">
                  <input
                    id={id + '-key'}
                    type="text"
                    value={binding.key}
                    readonly
                  />
                  <button
                    type="button"
                    class="icon-button"
                    aria-label={t('securityCopyKey')}
                    title={t('securityCopyKey')}
                    onclick={() => void copyKey(binding.key)}
                  >
                    <Copy size={15} />
                  </button>
                </div>
              </div>
            </div>
          {/if}
          <div class="form-field">
            <label for={id + '-code'}>{t('securityCode')}</label>
            <input
              id={id + '-code'}
              type="text"
              inputmode="numeric"
              autocomplete="one-time-code"
              maxlength={6}
              pattern={'[0-9]{6}'}
              required
              disabled={busy}
              bind:value={code}
              {...fields.attrs(
                id + '-code',
                import.meta.env.MODE === 'mock' ? id + '-mock-code' : undefined,
              )}
            />
            <Feedback
              id={id + '-code-feedback'}
              message={fields.message(id + '-code')}
              placement="field"
            />
            {#if import.meta.env.MODE === 'mock'}
              <Feedback
                id={id + '-mock-code'}
                message={t('securityMockCode')}
                tone="info"
                placement="field"
              />
            {/if}
          </div>
        {/if}
        <Feedback message={error} />
        <div class="dialog-actions">
          <Dialog.Close class="quiet-button" disabled={busy}>
            {t('cancel')}
          </Dialog.Close>
          <button class="primary-button" disabled={busy}>
            {#if busy}<PendingLabel />{:else}{t(labels[action.kind][2])}{/if}
          </button>
        </div>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>

<style>
  :global(.dialog-overlay.security-overlay) {
    z-index: 111;
  }
  :global(.join-dialog.security-dialog) {
    width: min(430px, calc(100vw - 28px));
    z-index: 112;
  }
  .join-content {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }
  .join-content label {
    margin: 0;
  }
  .join-content .dialog-actions {
    margin-top: 4px;
  }
  .security-binding {
    display: grid;
    justify-items: center;
    gap: 12px;
  }
  .security-binding canvas {
    width: 144px;
    height: 144px;
    image-rendering: pixelated;
  }
  .security-binding .form-field {
    width: 100%;
  }
  .security-key {
    display: flex;
    align-items: center;
    gap: 4px;
  }
  .security-key input {
    min-width: 0;
    font-family: monospace;
  }
</style>
