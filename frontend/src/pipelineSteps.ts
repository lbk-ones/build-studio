import { parameterLines, scriptTools, type Step } from './studio'

export type StepDraft = Omit<Step, 'args' | 'post'> & { argsText: string; selectedTool?: string; post?: StepDraft }

export function stepDraft({ args, settings, post, ...step }: Step): StepDraft {
  return { ...step, settings: settings && { ...settings }, argsText: (args ?? []).join('\n'), post: post ? stepDraft(post) : undefined }
}

export function savedStep({ argsText, selectedTool: _selectedTool, post, ...step }: StepDraft): Step {
  const supportsVersion = step.component === 'process' || scriptTools[step.component] ||
    step.component === 'git-vcs' || step.component === 'act'
  return { ...step, toolVersion: supportsVersion ? step.toolVersion : undefined, args: parameterLines(argsText),
    post: post ? savedStep(post) : undefined }
}
