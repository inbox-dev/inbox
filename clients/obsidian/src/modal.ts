import { type App, Modal, type Plugin, PluginSettingTab, Setting } from 'obsidian';
import { type NewTaskAttachment, submitNew } from '../../sdk/src/index.ts';
import { errorText, insertReplyText, logBoundary, notice, t, tidyRoots } from './helpers.ts';
import type { ObsidianPluginHost } from './views.ts';

export interface StagedAttachment extends NewTaskAttachment {
  bytes: Buffer;
  longText?: boolean;
}

export class NewTaskModal extends Modal {
  plugin: Pick<ObsidianPluginHost, 'store' | 'refresh'>;
  attachments: StagedAttachment[] = [];
  staging = 0;
  closed = false;
  submitFn: typeof submitNew = submitNew;

  constructor(
    app: App,
    plugin: Pick<ObsidianPluginHost, 'store' | 'refresh'>,
    submitFn: typeof submitNew = submitNew,
  ) {
    super(app);
    this.plugin = plugin;
    this.submitFn = submitFn;
  }

  override onOpen(): void {
    this.closed = false;
    this.contentEl.empty();
    this.contentEl.createEl('h2', { text: t('New Inbox task', '新建 Inbox 任务') });
    const workspaces = this.plugin.store.workspaces;
    if (!workspaces.length) {
      this.contentEl.setText(
        t('Add a workspace folder in plugin settings first.', '先在插件设置中添加工作区目录。'),
      );
      return;
    }
    const select = this.contentEl.createEl('select');
    for (const workspace of workspaces) {
      select.createEl('option', {
        text: `${workspace.label || workspace.kind} · ${workspace.root}`,
        value: workspace.root,
      });
    }
    const input = this.contentEl.createEl('textarea', {
      cls: 'inbox-receipt__reply',
      attr: { placeholder: t('Describe the task', '写下要委托的事') },
    });
    const pending = this.contentEl.createDiv({ cls: 'inbox-panel__attachments' });
    const renderPending = () => {
      pending.empty();
      for (const attachment of this.attachments) {
        const row = pending.createDiv({ cls: 'inbox-panel__row' });
        row.createSpan({
          text: `${attachment.name} (${t('staged until submission', '暂存，提交任务时一并收取')})`,
        });
        row.createEl('button', {
          text: attachment.longText ? t('Restore text', '恢复原文') : t('Remove', '移除'),
        }).onclick = () => {
          this.attachments = this.attachments.filter((item) => item !== attachment);
          if (attachment.longText) insertReplyText(input, attachment.bytes.toString('utf8'));
          renderPending();
        };
      }
    };
    const button = this.contentEl.createEl('button', { text: t('Submit task', '提交任务') });
    const stageFiles = async (files: File[]) => {
      this.staging++;
      button.disabled = true;
      try {
        const staged: StagedAttachment[] = [];
        for (const file of files) {
          staged.push({ name: file.name || 'image.png', bytes: Buffer.from(await file.arrayBuffer()) });
        }
        if (!this.closed) {
          this.attachments.push(...staged);
          renderPending();
        }
      } catch (error) {
        notice(
          `${t('Could not stage attachment. Original file remains in the clipboard or drag source', '附件暂存失败，原文件仍在剪贴板或拖放来源')}：${errorText(error)}`,
        );
      } finally {
        this.staging--;
        if (!this.closed) button.disabled = this.staging > 0;
      }
    };
    input.addEventListener('paste', (event) => {
      const files = [...(event.clipboardData?.files || [])];
      if (files.length) {
        event.preventDefault();
        void stageFiles(files);
        return;
      }
      const text = event.clipboardData?.getData('text/plain') || '';
      if ([...text].length > 100) {
        event.preventDefault();
        this.attachments.push({ name: 'pasted-text.txt', bytes: Buffer.from(text, 'utf8'), longText: true });
        renderPending();
      }
    });
    input.addEventListener('dragover', (event) => {
      if (event.dataTransfer?.files?.length) event.preventDefault();
    });
    input.addEventListener('drop', (event) => {
      const files = [...(event.dataTransfer?.files || [])];
      if (files.length) {
        event.preventDefault();
        void stageFiles(files);
      }
    });
    button.onclick = () => {
      if (!input.value.trim()) {
        notice(t('Enter a task description', '请输入任务内容'));
        return;
      }
      if (this.staging) {
        notice(t('Attachments are still being staged', '附件还在暂存，请稍候'));
        return;
      }
      const workspace = workspaces.find((w) => w.root === select.value);
      if (!workspace) return;
      button.disabled = true;
      try {
        const result = this.submitFn(workspace, input.value, { attachments: this.attachments });
        logBoundary('submit-new', { workspace }, result.state || 'written');
        notice(t('Task submitted. Waiting for Inbox to start it.', '已写入收件入口，等待后台确认启动'));
        this.close();
        void this.plugin.refresh(true);
      } catch (error) {
        button.disabled = false;
        logBoundary('submit-new', { workspace }, 'failed', error);
        notice(`${t('Submission failed', '提交失败')}：${errorText(error)}`);
      }
    };
  }

  override onClose(): void {
    this.closed = true;
    this.attachments = [];
  }
}

export class InboxSettings extends PluginSettingTab {
  plugin: ObsidianPluginHost & Plugin;

  constructor(app: App, plugin: ObsidianPluginHost & Plugin) {
    super(app, plugin);
    this.plugin = plugin;
  }

  override display(): void {
    this.containerEl.empty();
    new Setting(this.containerEl)
      .setName(t('Workspace folders', '工作区目录'))
      .setDesc(
        t(
          'One Inbox folder per line. Empty uses the default folder and current vault.',
          '每行一个 Inbox 目录。留空时查找默认目录和当前 Vault。',
        ),
      )
      .addTextArea((text) => {
        text.setValue((this.plugin.settings.workspaceRoots || []).join('\n'));
        text.onChange(async (value) => {
          this.plugin.settings.workspaceRoots = tidyRoots(value.split(/\r?\n/));
          await this.plugin.persist();
          await this.plugin.refresh(true);
        });
      });
  }
}
