import { ElMessage, ElMessageBox } from 'element-plus'

export interface ToastOptions {
  duration?: number
  showClose?: boolean
}

export const toast = {
  success: (message: string, options?: ToastOptions) => {
    return ElMessage.success({
      message,
      duration: options?.duration ?? 3000,
      showClose: options?.showClose ?? true,
    })
  },

  error: (message: string, options?: ToastOptions) => {
    return ElMessage.error({
      message,
      duration: options?.duration ?? 5000,
      showClose: options?.showClose ?? true,
    })
  },

  warning: (message: string, options?: ToastOptions) => {
    return ElMessage.warning({
      message,
      duration: options?.duration ?? 4000,
      showClose: options?.showClose ?? true,
    })
  },

  info: (message: string, options?: ToastOptions) => {
    return ElMessage.info({
      message,
      duration: options?.duration ?? 3000,
      showClose: options?.showClose ?? true,
    })
  },
}

export const confirm = (title: string, message: string): Promise<void> => {
  return ElMessageBox.confirm(message, title, {
    confirmButtonText: '确认',
    cancelButtonText: '取消',
    type: 'warning',
  }).then(
    () => {},
    () => Promise.reject(new Error('已取消')),
  )
}
