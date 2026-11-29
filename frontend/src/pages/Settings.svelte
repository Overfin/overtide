<!-- Settings: the password, adding, and when Overtide may remove titles
     on its own. -->
<script lang="ts">
  import { PageHead, Card, Setting, Status, Busy, Loading, Notice, toast, ask } from '@overfin/ui';
  import { get, put } from '../lib/api';
  import type { Settings } from '../lib/types-services';
  import PasswordForm from '../parts/settings/PasswordForm.svelte';
  import AddingSettings from '../parts/settings/AddingSettings.svelte';
  import ImportsSettings from '../parts/settings/ImportsSettings.svelte';

  let data = $state<Settings | null>(null);
  let failure = $state('');
  let autoMode = $state('disabled');
  let unassociated = $state(false);
  let incomplete = $state(false);
  let exclude = $state(false);
  let dryRun = $state(false);
  let seeding = $state<number | string>('');
  let status = $state<{ text: string; kind: '' | 'ok' | 'error' }>({ text: '', kind: '' });
  let password = $state(false);

  function fill(s: Settings) {
    data = s;
    autoMode = s.autoMode;
    unassociated = s.autoRemoveUnassociatedTorrents;
    incomplete = s.autoRemoveIncompleteTorrents;
    exclude = s.autoExcludeFromImportLists;
    dryRun = s.dryRun;
    // 0 is off, shown empty.
    seeding = s.privateMinSeedingDays || '';
  }

  async function load() {
    try {
      fill(await get<Settings>('/api/settings'));
    } catch (err) {
      failure = (err as Error).message;
    }
  }

  // removalRisk is what to ask before a save that starts real removals:
  // dry run turned off, or automatic removal switched to Auto. Null when
  // the save changes neither.
  function removalRisk(): { title: string; message: string; yes: string } | null {
    if (!data) return null;
    const dryOff = data.dryRun && !dryRun;
    const toAuto = data.autoMode !== 'auto' && autoMode === 'auto';
    if (dryOff && toAuto) {
      return {
        title: 'Start real removals?',
        message: 'Dry run goes off and automatic removal goes to Auto: Overtide will delete titles and torrents, with their files, on its own whenever a disk is over its target. Removals from the Plan page delete for real too.',
        yes: 'Start removing',
      };
    }
    if (dryOff) {
      return {
        title: 'Turn dry run off?',
        message: autoMode === 'auto'
          ? 'Removals will delete for real: automatic removal is on Auto, so Overtide will delete titles and torrents, with their files, on its own whenever a disk is over its target, and removals from the Plan page delete too.'
          : 'Removals will delete for real: removing from the Plan page deletes titles and torrents, with their files.' + (autoMode === 'confirm' ? ' Automatic removal stays on Confirm: it plans, you remove.' : ''),
        yes: 'Turn dry run off',
      };
    }
    if (toAuto) {
      return {
        title: 'Switch automatic removal to Auto?',
        message: dryRun
          ? 'Overtide will remove titles and torrents on its own whenever a disk is over its target. Dry run is on, so for now it only records what it would remove; once dry run is off, it deletes them with their files.'
          : 'Overtide will delete titles and torrents, with their files, on its own whenever a disk is over its target, with nobody confirming.',
        yes: 'Switch to Auto',
      };
    }
    return null;
  }

  async function save() {
    status = { text: '', kind: '' };
    // An empty field means 0, off.
    const raw = String(seeding ?? '').trim();
    const days = raw === '' ? 0 : Number(raw);
    if (!Number.isInteger(days)) {
      status = { text: 'Days of seeding for private torrents must be a whole number', kind: 'error' };
      return;
    }
    const risk = removalRisk();
    if (risk && !(await ask(risk.message, { title: risk.title, yes: risk.yes, danger: true }))) return;
    try {
      fill(await put<Settings>('/api/settings/removal', {
        autoMode,
        autoRemoveUnassociatedTorrents: unassociated,
        dryRun,
        autoExcludeFromImportLists: exclude,
        autoRemoveIncompleteTorrents: incomplete,
        privateMinSeedingDays: days,
      }));
      status = { text: 'Removal settings saved.', kind: 'ok' };
    } catch (err) {
      status = { text: (err as Error).message, kind: 'error' };
    }
  }

  load();
</script>

<PageHead title="Settings" description="Your password, how Overtide adds titles and where they go, and when it may remove titles on its own." />

{#if failure}
  <Notice warn>{failure}</Notice>
{:else if !data}
  <Loading />
{:else}
  <Card title="Change password">
    <button type="button" onclick={() => (password = true)}>Update password</button>
  </Card>

  <AddingSettings />
  <ImportsSettings />

  <Card title="Automatic removal">
    <Setting label="Automatic removal" hint={'Disabled: the evaluation never runs. Confirm: it evaluates candidates on schedule but never submits anything — review and remove them yourself. Auto: it submits them on its own. Each service also needs "Include in cleanup plans" ticked in its own settings before anything it owns is planned.'}>
      {#snippet children(ids)}
        <select bind:value={autoMode} aria-labelledby={ids.label} aria-describedby={ids.hint}>
          <option value="disabled">Disabled</option>
          <option value="confirm">Confirm</option>
          <option value="auto">Auto</option>
        </select>
      {/snippet}
    </Setting>
    <Setting label="Also remove torrents with no known owner" hint="Off by default: Overtide has no relationship to judge these safe to delete unattended.">
      {#snippet children(ids)}<input type="checkbox" bind:checked={unassociated} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
    </Setting>
    <Setting label="Allow automatic removal of incomplete torrents" hint="Off by default: whether automatic removal may pick an incomplete download. The cleanup plan still lists them, to remove by hand. A torrent added in the last 7 days is never picked on its own.">
      {#snippet children(ids)}<input type="checkbox" bind:checked={incomplete} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
    </Setting>
    <Setting label="Add removed media to import list exclusions" hint={'Off by default: same effect as checking "Add to import list exclusions" on the manual removal overlay, but applied automatically. Prevents a configured import list from re-adding what was just removed.'}>
      {#snippet children(ids)}<input type="checkbox" bind:checked={exclude} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
    </Setting>
    <Setting label="Dry run" hint="Simulates every removal, manual or automatic, without deleting anything. Turn this off once you trust what's being selected.">
      {#snippet children(ids)}<input type="checkbox" bind:checked={dryRun} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
    </Setting>
    <Setting label="Keep private torrents at least (days)" hint="Off when empty or 0. For private trackers that require a seeding time: a private torrent, and the title it's hardlinked to, stay until it has seeded this long.">
      {#snippet children(ids)}<input type="number" min="0" max="3650" step="1" placeholder="0" bind:value={seeding} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
    </Setting>
    {#snippet foot()}
      <Status text={status.text} kind={status.kind} />
      <Busy kind="primary" action={save}>Save</Busy>
    {/snippet}
  </Card>
{/if}

{#if password}
  <PasswordForm saved={() => toast('Password updated.')} close={() => (password = false)} />
{/if}
