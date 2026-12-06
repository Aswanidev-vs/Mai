#version 450

// MToon subset: base color texture, toon-stepped diffuse with a shade color,
// alpha mask/blend. Matcap, rim, emission and outline are not implemented yet
// (see DESIGN.md).

layout(location = 0) in vec2 fragUV;
layout(location = 1) in vec3 fragNormal;

layout(location = 0) out vec4 outColor;

layout(set = 1, binding = 0) uniform sampler2D baseColorTex;
layout(set = 1, binding = 1) uniform sampler2D shadeMultiplyTex;

layout(push_constant) uniform Material
{
    vec4 baseColorFactor;  // rgba
    vec4 shadeColor;       // rgb, w = shadingToony
    vec4 params;           // x = shadingShift, y = alphaCutoff, z = hasTexture, w = alphaMode
} mat;

const int ALPHA_MASK = 1;
const int ALPHA_BLEND = 2;
const vec3 LIGHT_DIR = vec3(0.45, 0.7, 0.55);

void main()
{
    vec4 base = mat.baseColorFactor;
    if (mat.params.z > 0.5) base *= texture(baseColorTex, fragUV);

    int alphaMode = int(mat.params.w + 0.5);
    float alpha = base.a;
    if (alphaMode == ALPHA_MASK) {
        if (alpha < mat.params.y) discard;
        alpha = 1.0;
    } else if (alphaMode != ALPHA_BLEND) {
        alpha = 1.0; // OPAQUE: texture alpha is ignored
    }

    vec3 N = normalize(fragNormal);
    float dotNL = clamp(dot(N, normalize(LIGHT_DIR)), -1.0, 1.0);

    // MToon's toon ramp: a linearstep of width (1 - toony) around the
    // terminator, shifted by shadingShift. Ported from three-vrm's
    // getShading() so the native ramp matches the reference renderer.
    float feather = max(1.0 - mat.shadeColor.w, 0.001);
    float lit = clamp((dotNL + mat.params.x + feather) / (2.0 * feather), 0.0, 1.0);

    // MToon shade color is a tint over the shade multiply texture; using the
    // factor alone paints white whenever the asset leaves the factor at 1 and
    // relies on the texture for its shading.
    vec3 shade = mat.shadeColor.rgb * texture(shadeMultiplyTex, fragUV).rgb;
    vec3 color = mix(shade, base.rgb, lit);
    outColor = vec4(color, alpha);
}
