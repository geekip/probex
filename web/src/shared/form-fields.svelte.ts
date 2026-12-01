import { t } from './settings.svelte';

export function formFields() {
  let issue = $state<{ field: string; message: string }>();
  function set(field: string, message: string) {
    issue = { field, message };
  }
  function message(field: string) {
    return issue?.field === field ? issue.message : undefined;
  }
  function clear(field?: string) {
    if (field === undefined || issue?.field === field) issue = undefined;
  }
  return {
    set,
    message,
    clear,
    clearInput(event: Event) {
      clear((event.target as HTMLElement).id);
    },
    attrs(field: string, hint?: string) {
      const invalid = !!message(field);
      return {
        'aria-invalid': invalid || undefined,
        'aria-describedby': invalid ? field + '-feedback' : hint,
      };
    },
    validate(form: HTMLFormElement) {
      issue = undefined;
      const input = form.querySelector<HTMLInputElement>(
        'input:invalid, textarea:invalid',
      );
      if (!input) return true;

      const { validity } = input;
      const text = validity.valueMissing
        ? t('fieldRequired')
        : validity.rangeOverflow || validity.rangeUnderflow
          ? t('fieldRange')
              .replace('{min}', input.min)
              .replace('{max}', input.max)
          : t('fieldInvalid');
      set(input.id, text);
      input.focus();
      return false;
    },
  };
}
