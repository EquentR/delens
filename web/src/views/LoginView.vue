<template>
  <main class="page page--narrow page--center">
    <div class="card login">
      <h1>DeLens / 决镜</h1>
      <p class="lead">请使用单点登录（OIDC）进入管理控制台。</p>
      <!-- 整页跳转到后端 /auth/login，再由后端重定向到身份提供方。 -->
      <a class="btn btn--primary btn--block" href="/auth/login" data-testid="login-link">使用单点登录登录</a>
    </div>
  </main>
</template>