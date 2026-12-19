package dev.aura.mobile.avatar

import android.graphics.RuntimeShader
import android.os.Build
import androidx.annotation.RequiresApi
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ShaderBrush

private const val OBSIDIAN_ORB_AGSL = """
uniform float2 uResolution;
uniform float uTime;
uniform float uRms;
uniform float uOpenJaw;
uniform float uStateId;
uniform half4 uCore;
uniform half4 uShell;
uniform half4 uRim;

half4 main(float2 fragCoord) {
    float2 uv = (fragCoord - 0.5 * uResolution) / min(uResolution.x, uResolution.y);
    float dist = length(uv);
    if (dist > 0.5) {
        return half4(0.0);
    }
    float angle = atan(uv.y, uv.x);
    float pulse = 0.04 * sin(uTime * 2.8 + angle * 3.0) * (0.35 + uRms * 1.4);
    float coreRadius = 0.22 + uRms * 0.10 + uOpenJaw * 0.06 + pulse;
    float coreGlow = smoothstep(coreRadius + 0.14, coreRadius - 0.10, dist);
    float rimGlow = smoothstep(0.49, 0.41, dist) * smoothstep(0.32, 0.44, dist);
    half4 col = mix(uShell, uCore, half(coreGlow));
    col = mix(col, uRim, half(rimGlow * (0.65 + 0.35 * sin(uTime * 2.0 + uStateId))));
    float alpha = smoothstep(0.50, 0.47, dist);
    return half4(col.rgb * half(alpha), half(alpha));
}
"""

@RequiresApi(Build.VERSION_CODES.TIRAMISU)
private object ObsidianOrbShaderHolder {
    private val cachedShader: RuntimeShader? by lazy {
        runCatching { RuntimeShader(OBSIDIAN_ORB_AGSL) }.getOrNull()
    }
    private val cachedBrush: ShaderBrush? by lazy {
        cachedShader?.let { ShaderBrush(it) }
    }

    fun updateAndGetBrush(
        widthPx: Float,
        heightPx: Float,
        timeSeconds: Float,
        rms: Float,
        openJaw: Float,
        stateId: Int,
        coreColor: Color,
        shellColor: Color,
        rimColor: Color,
    ): Brush? {
        val shader = cachedShader ?: return null
        val brush = cachedBrush ?: return null
        shader.setFloatUniform("uResolution", widthPx, heightPx)
        shader.setFloatUniform("uTime", timeSeconds)
        shader.setFloatUniform("uRms", rms.coerceIn(0f, 1f))
        shader.setFloatUniform("uOpenJaw", openJaw.coerceIn(0f, 1f))
        shader.setFloatUniform("uStateId", stateId.toFloat())
        shader.setFloatUniform("uCore", coreColor.red, coreColor.green, coreColor.blue, 1f)
        shader.setFloatUniform("uShell", shellColor.red, shellColor.green, shellColor.blue, 1f)
        shader.setFloatUniform("uRim", rimColor.red, rimColor.green, rimColor.blue, 1f)
        return brush
    }
}

actual fun isPlatformAvatarShaderSupported(): Boolean =
    Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU

actual fun createPlatformAvatarShaderBrush(
    widthPx: Float,
    heightPx: Float,
    timeSeconds: Float,
    rms: Float,
    openJaw: Float,
    stateId: Int,
    coreColor: Color,
    shellColor: Color,
    rimColor: Color,
): Brush? {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU || widthPx <= 0f || heightPx <= 0f) {
        return null
    }
    return ObsidianOrbShaderHolder.updateAndGetBrush(
        widthPx = widthPx,
        heightPx = heightPx,
        timeSeconds = timeSeconds,
        rms = rms,
        openJaw = openJaw,
        stateId = stateId,
        coreColor = coreColor,
        shellColor = shellColor,
        rimColor = rimColor,
    )
}
